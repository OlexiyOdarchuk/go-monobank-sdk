package jar_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// The numbers in this file are written out, not taken from the package:
// they are the documented defaults, the same as in the shared client and in
// monobank-rs (3 attempts, 500 ms, 30 s).

const jarAnswer = `{"jarId":"abc123","title":"Збір","ownerName":"Doe","amount":12345,"goal":100000,"currency":980}`

// scriptedBank answers the i-th request with the i-th step, and later
// requests with the last one. It is the transport of the client, so no
// socket is opened and a test can run under synctest's fake clock.
type scriptedBank struct {
	mu    sync.Mutex
	steps []bankStep
	calls []bankCall
	// before runs at the start of every request, before it is answered.
	before func()
	// closed counts the response bodies the client has closed.
	closed atomic.Int32
}

type bankStep struct {
	status     int
	body       string
	retryAfter string
	err        error // a failure of the transport, instead of an answer
	// bodyErr, if set, breaks the body after body: the read fails with it,
	// as a connection that drops mid-answer does.
	bodyErr error
}

type bankCall struct {
	method      string
	url         string
	accept      string
	contentType string
	// body is what the request carried when it reached the transport. A
	// request that reused a body already read would show an empty one.
	body string
	at   time.Time
}

func (s *scriptedBank) RoundTrip(r *http.Request) (*http.Response, error) {
	// Read and close the request body as a real transport does.
	var sent []byte
	if r.Body != nil {
		sent, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
	}
	s.mu.Lock()
	step := s.steps[min(len(s.calls), len(s.steps)-1)]
	s.calls = append(s.calls, bankCall{
		method: r.Method, url: r.URL.String(), accept: r.Header.Get("Accept"),
		contentType: r.Header.Get("Content-Type"), body: string(sent), at: time.Now(),
	})
	before := s.before
	s.mu.Unlock()
	if before != nil {
		before()
	}
	if step.err != nil {
		return nil, step.err
	}
	h := http.Header{}
	if step.retryAfter != "" {
		h.Set("Retry-After", step.retryAfter)
	}
	body := step.body
	if body == "" {
		body = `{"errorDescription":"later"}`
		if step.status == http.StatusOK {
			body = jarAnswer
		}
	}

	var rd io.Reader = strings.NewReader(body)
	if step.bodyErr != nil {
		rd = io.MultiReader(rd, errReader{step.bodyErr})
	}

	return &http.Response{
		StatusCode: step.status, Header: h, ContentLength: -1,
		Body: &countedBody{Reader: rd, closed: &s.closed}, Request: r,
	}, nil
}

// countedBody counts its Close calls, to see that no attempt leaves its
// body open.
type countedBody struct {
	io.Reader
	closed *atomic.Int32
}

func (b *countedBody) Close() error {
	b.closed.Add(1)

	return nil
}

func (s *scriptedBank) pauses() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []time.Duration
	for i := 1; i < len(s.calls); i++ {
		out = append(out, s.calls[i].at.Sub(s.calls[i-1].at))
	}

	return out
}

func (s *scriptedBank) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.calls)
}

func clientOver(t *testing.T, s *scriptedBank, opts ...jar.Option) *jar.Client {
	t.Helper()
	c, err := jar.New(append([]jar.Option{jar.WithHTTPClient(&http.Client{Transport: s})}, opts...)...)
	require.NoError(t, err)

	return c
}

func lookUp(ctx context.Context, c *jar.Client) (*jar.Info, error) {
	return c.ByLongID(ctx, "abc123")
}

func TestRetry_succeedsAfterTransientStatus(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusNotImplemented, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 599} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: status}, {status: http.StatusOK}}}

				info, err := lookUp(t.Context(), clientOver(t, s))

				require.NoError(t, err)
				assert.Equal(t, "abc123", info.JarID)
				assert.Equal(t, int64(12345), info.Amount)
				assert.Equal(t, 2, s.count())
			})
		})
	}
}

// The same request goes out every time.
func TestRetry_everyAttemptIsTheSameGET(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 503}}}

		_, err := lookUp(t.Context(), clientOver(t, s))

		require.Error(t, err)
		require.Equal(t, 3, s.count())
		for _, call := range s.calls {
			assert.Equal(t, http.MethodGet, call.method)
			assert.Equal(t, "https://api.monobank.ua/bank/jar/abc123", call.url)
			assert.Equal(t, "application/json", call.accept)
		}
	})
}

func TestRetry_waitsForShortRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "2"}, {status: 200}}}

		_, err := lookUp(t.Context(), clientOver(t, s))

		require.NoError(t, err)
		assert.Equal(t, []time.Duration{2 * time.Second}, s.pauses())
	})
}

// "Retry-After: 0" and a date in the past still leave a short pause, and a
// date in the future is waited for.
func TestRetry_retryAfterForms(t *testing.T) {
	// synctest's clock starts at a whole second, so a date is exact.
	future := func() string { return time.Now().Add(7 * time.Second).UTC().Format(http.TimeFormat) }
	past := func() string { return time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat) }
	for name, tc := range map[string]struct {
		header func() string
		want   time.Duration
	}{
		"zero":           {func() string { return "0" }, 50 * time.Millisecond},
		"date in future": {future, 7 * time.Second},
		"date in past":   {past, 50 * time.Millisecond},
		"padded seconds": {func() string { return " 3 " }, 3 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 503, retryAfter: tc.header()}, {status: 200}}}

				_, err := lookUp(t.Context(), clientOver(t, s))

				require.NoError(t, err)
				assert.Equal(t, []time.Duration{tc.want}, s.pauses())
			})
		})
	}
}

// A value that is not a wait is no hint: the backoff decides.
func TestRetry_unreadableRetryAfterFallsBackToBackoff(t *testing.T) {
	for _, header := range []string{"soon", "-5", "1.5"} {
		t.Run(header, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 503, retryAfter: header}, {status: 200}}}

				_, err := lookUp(t.Context(), clientOver(t, s))

				require.NoError(t, err)
				p := s.pauses()
				require.Len(t, p, 1)
				assert.GreaterOrEqual(t, p[0], 250*time.Millisecond)
				assert.LessOrEqual(t, p[0], 500*time.Millisecond)
			})
		})
	}
}

// A wait of exactly the maximum is slept; a second more is not.
func TestRetry_maximumWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "30"}, {status: 200}}}

		_, err := lookUp(t.Context(), clientOver(t, s))

		require.NoError(t, err)
		assert.Equal(t, []time.Duration{30 * time.Second}, s.pauses())
	})
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "31"}, {status: 200}}}
		start := time.Now()

		info, err := lookUp(t.Context(), clientOver(t, s))

		assert.Nil(t, info)
		require.ErrorIs(t, err, jar.ErrRateLimited)
		var apiErr *jar.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, 429, apiErr.StatusCode)
		assert.Equal(t, 1, s.count())
		assert.Zero(t, time.Since(start))
	})
}

// A hint beyond what a number can hold, or beyond a day, is a long wait,
// not a missing one: it ends the call at once too.
func TestRetry_hugeRetryAfterReturnsAtOnce(t *testing.T) {
	for _, header := range []string{"99999999999999999999", "9999999999", "86401", "+100000"} {
		t.Run(header, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: header}, {status: 200}}}
				start := time.Now()

				_, err := lookUp(t.Context(), clientOver(t, s))

				require.ErrorIs(t, err, jar.ErrRateLimited)
				assert.Equal(t, 1, s.count())
				assert.Zero(t, time.Since(start))
			})
		})
	}
}

// A hint is cut to a day. It shows only with a maximum above a day: the
// default one cuts the call off long before.
func TestRetry_retryAfterCeilingIsADay(t *testing.T) {
	future := func() string { return time.Now().Add(48 * time.Hour).UTC().Format(http.TimeFormat) }
	for name, header := range map[string]func() string{
		"seconds":                     func() string { return "172800" },
		"more than an int can hold":   func() string { return "99999999999999999999" },
		"with a plus sign":            func() string { return "+99999999999999999999" },
		"with a plus sign and zeroes": func() string { return "+000099999999999999999999" },
		"date":                        future,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: header()}, {status: 200}}}

				_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(3, 0, 72*time.Hour)))

				require.NoError(t, err)
				assert.Equal(t, []time.Duration{24 * time.Hour}, s.pauses())
			})
		})
	}
}

// The pause does not wrap around for a long run of attempts or a huge base:
// it stays at the maximum, with its jitter, and never drops to the floor.
func TestRetry_backoffDoesNotOverflow(t *testing.T) {
	for name, tc := range map[string]struct {
		attempts int
		base     time.Duration
	}{
		"many attempts": {attempts: 80, base: time.Millisecond},
		"huge base":     {attempts: 4, base: time.Duration(1 << 62)},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 503}}}

				_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(tc.attempts, tc.base, time.Second)))

				require.Error(t, err)
				assert.Equal(t, tc.attempts, s.count())
				for i, p := range s.pauses() {
					whole := time.Second
					if tc.base < time.Second && i < 10 {
						whole = tc.base << i
					}
					// No pause is shorter than 50 ms, so a small base starts there.
					assert.GreaterOrEqual(t, p, max(whole/2, 50*time.Millisecond), "pause %d", i)
					assert.LessOrEqual(t, p, max(whole, 50*time.Millisecond), "pause %d", i)
				}
			})
		})
	}
}

// Three attempts. The pauses grow from 500 ms, each cut by jitter to
// between a half and the whole.
func TestRetry_attemptsAndPauses(t *testing.T) {
	for name, opts := range map[string][]jar.Option{
		"no option":     nil,
		"attempts 0":    {jar.WithRetry(0, 0, 0)},
		"0 after own":   {jar.WithRetry(7, time.Minute, time.Hour), jar.WithRetry(0, 0, 0)},
		"three spelled": {jar.WithRetry(3, 500*time.Millisecond, 30*time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 503}}}
				start := time.Now()

				info, err := lookUp(t.Context(), clientOver(t, s, opts...))

				assert.Nil(t, info)
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, 503, apiErr.StatusCode)
				assert.Equal(t, 3, s.count())
				p := s.pauses()
				require.Len(t, p, 2)
				assert.GreaterOrEqual(t, p[0], 250*time.Millisecond)
				assert.LessOrEqual(t, p[0], 500*time.Millisecond)
				assert.GreaterOrEqual(t, p[1], 500*time.Millisecond)
				assert.LessOrEqual(t, p[1], time.Second)
				assert.Equal(t, p[0]+p[1], time.Since(start), "no pause after the last attempt")
			})
		})
	}
}

// What comes back after the last attempt is the bank's last answer, in the
// shape it always had: the retries add nothing to the text.
func TestRetry_lastAnswerKeepsItsShape(t *testing.T) {
	for name, tc := range map[string]struct {
		step    bankStep
		text    string
		limited bool
	}{
		"429":      {bankStep{status: 429, body: `{"errCode":"TMR","errText":"Too many requests"}`}, "jar: rate limited: jar: 429 TMR: Too many requests", true},
		"429 bare": {bankStep{status: 429, body: `<html>429</html>`}, "jar: rate limited: jar: 429", true},
		"502":      {bankStep{status: 502, body: `<html>bad gateway</html>`}, "jar: 502", false},
		"500 TMR":  {bankStep{status: 500, body: `{"errCode":"TMR","errText":"x"}`}, "jar: rate limited: jar: 500 TMR: x", true},
		// The status decides what is repeated, not the code.
		"429 number":  {bankStep{status: 429, body: `{"errCode":1,"errText":"x"}`}, "jar: rate limited: jar: 429 1: x", true},
		"500 number":  {bankStep{status: 500, body: `{"errCode":1004,"errText":"x"}`}, "jar: 500 1004: x", false},
		"500 boolean": {bankStep{status: 500, body: `{"errCode":true,"errText":"x"}`}, "jar: 500: x", false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{tc.step}}

				_, err := lookUp(t.Context(), clientOver(t, s))

				assert.Equal(t, 3, s.count())
				assert.EqualError(t, err, tc.text)
				assert.Equal(t, tc.limited, errors.Is(err, jar.ErrRateLimited))
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, tc.step.status, apiErr.StatusCode)
				assert.Equal(t, tc.step.body, string(apiErr.Body))
			})
		})
	}
}

// The numbers of WithRetry are the numbers of the shared client's.
func TestRetry_withRetryNumbers(t *testing.T) {
	t.Run("attempts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 503}}}

			_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(5, 100*time.Millisecond, time.Second)))

			require.Error(t, err)
			assert.Equal(t, 5, s.count())
			for i, p := range s.pauses() {
				// A half to the whole of 100 ms << i, never over the maximum.
				whole := min(100*time.Millisecond<<i, time.Second)
				assert.GreaterOrEqual(t, p, whole/2, "pause %d", i)
				assert.LessOrEqual(t, p, whole, "pause %d", i)
			}
		})
	})
	t.Run("maximum applies to Retry-After", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "5"}, {status: 200}}}
			_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(3, 0, 5*time.Second)))
			require.NoError(t, err)
			assert.Equal(t, []time.Duration{5 * time.Second}, s.pauses())
		})
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "6"}, {status: 200}}}
			_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(3, 0, 5*time.Second)))
			require.ErrorIs(t, err, jar.ErrRateLimited)
			assert.Equal(t, 1, s.count())
		})
	})
	t.Run("a delay that is not positive keeps the default", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "30"}, {status: 200}}}
			_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(3, -1, -1)))
			require.NoError(t, err)
			assert.Equal(t, []time.Duration{30 * time.Second}, s.pauses())
		})
	})
	t.Run("zeros keep the default maximum", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "31"}, {status: 200}}}
			_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(3, 0, 0)))
			require.ErrorIs(t, err, jar.ErrRateLimited)
			assert.Equal(t, 1, s.count())
		})
	})
	t.Run("a later call keeps the maximum of an earlier one", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "11"}, {status: 200}}}
			opts := []jar.Option{jar.WithRetry(5, 4*time.Second, 10*time.Second), jar.WithRetry(2, 0, 0)}
			_, err := lookUp(t.Context(), clientOver(t, s, opts...))
			require.ErrorIs(t, err, jar.ErrRateLimited)
			assert.Equal(t, 1, s.count())
		})
	})
	t.Run("a later call keeps the delays of an earlier one", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 503}, {status: 200}}}
			opts := []jar.Option{jar.WithRetry(5, 4*time.Second, 10*time.Second), jar.WithRetry(2, 0, 0)}

			_, err := lookUp(t.Context(), clientOver(t, s, opts...))

			require.NoError(t, err)
			p := s.pauses()
			require.Len(t, p, 1)
			assert.GreaterOrEqual(t, p[0], 2*time.Second)
			assert.LessOrEqual(t, p[0], 4*time.Second)
		})
	})
}

// A maximum below the shortest pause still caps it: the pause is the
// maximum, not the floor.
func TestRetry_maximumBelowTheFloor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 503}}}

		_, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(3, 5*time.Millisecond, 10*time.Millisecond)))

		require.Error(t, err)
		assert.Equal(t, []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}, s.pauses())
	})
}

// The pause is drawn at random, so that clients that failed together do
// not come back together.
func TestRetry_pausesAreJittered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		seen := map[time.Duration]bool{}
		for range 20 {
			s := &scriptedBank{steps: []bankStep{{status: 503}, {status: 200}}}
			_, err := lookUp(t.Context(), clientOver(t, s))
			require.NoError(t, err)
			seen[s.pauses()[0]] = true
		}

		assert.Greater(t, len(seen), 1)
	})
}

func TestRetry_oneTurnsRetriesOff(t *testing.T) {
	for _, attempts := range []int{1, -1} {
		t.Run(strconv.Itoa(attempts), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 503, retryAfter: "1"}, {status: 200}}}
				start := time.Now()

				info, err := lookUp(t.Context(), clientOver(t, s, jar.WithRetry(attempts, 0, 0)))

				assert.Nil(t, info)
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, 503, apiErr.StatusCode)
				assert.Equal(t, 1, s.count())
				assert.Zero(t, time.Since(start))
			})
		})
	}
}

// Statuses that are answers, not accidents, end the call at once. A
// missing jar is the one a caller meets: it is not retried.
func TestRetry_permanentAnswerOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		step bankStep
		want error
	}{
		{"404", bankStep{status: 404, body: `{"errCode":"NOT_FOUND","errText":"jar not found"}`}, jar.ErrNotFound},
		{"404 without body", bankStep{status: 404}, jar.ErrNotFound},
		{"400 invalid alias", bankStep{status: 400, body: invalidAliasBody}, jar.ErrNotFound},
		{"400", bankStep{status: 400}, nil},
		{"401", bankStep{status: 401}, nil},
		{"403", bankStep{status: 403}, nil},
		{"408", bankStep{status: 408}, nil},
		{"302", bankStep{status: 302}, nil},
		{"499", bankStep{status: 499}, nil},
		{"600", bankStep{status: 600}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{tc.step, {status: 200}}}

				info, err := lookUp(t.Context(), clientOver(t, s))

				assert.Nil(t, info)
				require.Error(t, err)
				if tc.want != nil {
					require.ErrorIs(t, err, tc.want)
				}
				assert.Equal(t, 1, s.count())
			})
		})
	}
}

// A 200 is an answer whatever its body says, so even one that reports a
// limit is returned as it is, as before.
func TestRetry_200AnswersAreNotRetried(t *testing.T) {
	for name, body := range map[string]string{
		"TMR":        `{"errCode":"TMR","errText":"Too many requests"}`,
		"other code": `{"errCode":"7015","errText":"x"}`,
		"number":     `{"errCode":429,"errText":"x"}`,
		"boolean":    `{"errCode":true,"errText":"x"}`,
		"no fields":  `{}`,
		"not JSON":   `<html>`,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 200, body: body}, {status: 200}}}

				_, err := lookUp(t.Context(), clientOver(t, s))

				require.Error(t, err)
				assert.Equal(t, 1, s.count())
			})
		})
	}
}

// A failure of the transport is retried like a 5xx: a lookup changes nothing.
func TestRetry_transportFailure(t *testing.T) {
	reset := errors.New("connection reset")
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{err: reset}, {status: 200}}}

		info, err := lookUp(t.Context(), clientOver(t, s))

		require.NoError(t, err)
		assert.Equal(t, "abc123", info.JarID)
		assert.Equal(t, 2, s.count())
		assert.GreaterOrEqual(t, s.pauses()[0], 250*time.Millisecond)
	})
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{err: reset}}}

		_, err := lookUp(t.Context(), clientOver(t, s))

		require.ErrorIs(t, err, reset)
		require.ErrorContains(t, err, "jar: do request: ")
		assert.Equal(t, 3, s.count())

		_, err = lookUp(t.Context(), clientOver(t, s, jar.WithRetry(1, 0, 0)))
		require.ErrorIs(t, err, reset)
		assert.Equal(t, 4, s.count())
	})
}

// The answer's text names the field that cannot be read, not its value.
func TestDecodeErrorNamesTheField(t *testing.T) {
	const value = "48150000999"
	s := &scriptedBank{steps: []bankStep{{status: 200, body: `{"jarId":"a","amount":"` + value + `","jarAmount":"` + value + `"}`}}}
	_, err := lookUp(t.Context(), clientOver(t, s))
	require.EqualError(t, err, `jar: decode response: field "amount" is not a whole number: jar: 200`)
	_, err = clientOver(t, s).ByShortID(t.Context(), "x")
	require.EqualError(t, err, `jar: decode response: field "jarAmount" is not a whole number: jar: 200`)
}

// The answer's status is what decides, not whether its body arrived whole:
// a 429 or 5xx whose body breaks off is still retried, and still the bank's
// answer when the attempts run out. Only a 200 needs its body.
func TestRetry_brokenBodyOfTransientStatus(t *testing.T) {
	broken := io.ErrUnexpectedEOF
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(strconv.Itoa(status)+" then 200", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: status, body: `<html>`, bodyErr: broken}, {status: 200}}}

				info, err := lookUp(t.Context(), clientOver(t, s))

				require.NoError(t, err)
				assert.Equal(t, "abc123", info.JarID)
				assert.Equal(t, 2, s.count())
			})
		})
		t.Run(strconv.Itoa(status)+" every time", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: status, body: `<html>`, bodyErr: broken}}}

				info, err := lookUp(t.Context(), clientOver(t, s))

				assert.Nil(t, info)
				assert.Equal(t, 3, s.count())
				require.NotErrorIs(t, err, broken, "the status is the answer, not the read")
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, status, apiErr.StatusCode)
				assert.Equal(t, `<html>`, string(apiErr.Body), "what arrived stays in Body")
				assert.Equal(t, status == http.StatusTooManyRequests, errors.Is(err, jar.ErrRateLimited))
			})
		})
	}
}

// A 200 whose body breaks off has no jar to return: it is a failed read, and
// is repeated as one without an answer.
func TestRetry_brokenBodyOf200IsAFailedRead(t *testing.T) {
	broken := bankStep{status: 200, body: `{"jarId"`, bodyErr: io.ErrUnexpectedEOF}
	for name, look := range map[string]func(context.Context, *jar.Client) error{
		"ByLongID":  func(ctx context.Context, c *jar.Client) error { _, err := lookUp(ctx, c); return err },
		"ByShortID": func(ctx context.Context, c *jar.Client) error { _, err := c.ByShortID(ctx, "abc123"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{broken, broken, broken, {status: 200}}}
				err := look(t.Context(), clientOver(t, s))
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				require.ErrorContains(t, err, "jar: read response body")
				assert.Equal(t, 3, s.count())
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{broken, {status: 200}}}
		info, err := lookUp(t.Context(), clientOver(t, s))
		require.NoError(t, err)
		assert.NotNil(t, info)
		assert.Equal(t, 2, s.count())
	})
}

// Every attempt closes its response body, whatever the answer was.
func TestRetry_everyBodyIsClosed(t *testing.T) {
	for name, steps := range map[string][]bankStep{
		"success":                   {{status: 200}},
		"transient then success":    {{status: 503}, {status: 429}, {status: 200}},
		"transient every time":      {{status: 503}},
		"transient with long wait":  {{status: 429, retryAfter: "31"}},
		"not found":                 {{status: 404}},
		"other status":              {{status: 400}},
		"200 that reports an error": {{status: 200, body: `{"errCode":"TMR"}`}},
		"broken body":               {{status: 503, bodyErr: io.ErrUnexpectedEOF}, {status: 200, bodyErr: io.ErrUnexpectedEOF}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: steps}

				_, _ = lookUp(t.Context(), clientOver(t, s))

				require.Positive(t, s.count())
				assert.EqualValues(t, s.count(), s.closed.Load(), "one Close per request")
			})
		})
	}
}

func TestRetry_emptyIDSendsNothing(t *testing.T) {
	s := &scriptedBank{steps: []bankStep{{status: 200}}}

	_, err := clientOver(t, s).ByLongID(t.Context(), "")

	require.ErrorIs(t, err, jar.ErrEmptyJarID)
	assert.Zero(t, s.count())
}

// A pause the caller's deadline would cut short is not begun: the answer
// would be the same, only later. The error still says what the bank
// answered, not only that the time is up.
func TestRetry_deadlineBeforeEndOfPause(t *testing.T) {
	for name, tc := range map[string]struct {
		retryAfter string // "" gives a backoff of 250 to 500 ms
		deadline   time.Duration
		calls      int
		elapsed    time.Duration
	}{
		"shorter than Retry-After":     {retryAfter: "20", deadline: 5 * time.Second, calls: 1},
		"shorter than the backoff":     {deadline: 200 * time.Millisecond, calls: 1},
		"exactly at the pause's end":   {retryAfter: "20", deadline: 20 * time.Second, calls: 1},
		"just after the pause's end":   {retryAfter: "20", deadline: 20*time.Second + 1, calls: 2, elapsed: 20 * time.Second},
		"no deadline, the pause slept": {retryAfter: "20", calls: 2, elapsed: 20 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: tc.retryAfter}, {status: 200}}}
				ctx := t.Context()
				if tc.deadline > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.deadline)
					defer cancel()
				}
				start := time.Now()

				info, err := lookUp(ctx, clientOver(t, s))

				assert.Equal(t, tc.elapsed, time.Since(start))
				assert.Equal(t, tc.calls, s.count())
				if tc.calls == 2 {
					require.NoError(t, err)
					assert.Equal(t, "abc123", info.JarID)
					return
				}
				assert.Nil(t, info)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NotErrorIs(t, err, context.Canceled)
				require.ErrorIs(t, err, jar.ErrRateLimited)
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, 429, apiErr.StatusCode)
				require.NoError(t, ctx.Err(), "returned before the deadline")
				assert.EqualError(t, err, "context deadline exceeded while waiting to retry: jar: rate limited: jar: 429: later")
			})
		})
	}
}

func TestRetry_cancelledDuringPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "20"}, {status: 200}}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(5*time.Second, cancel)
		start := time.Now()

		info, err := lookUp(ctx, clientOver(t, s))

		assert.Nil(t, info)
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, jar.ErrRateLimited)
		var apiErr *jar.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, 429, apiErr.StatusCode)
		assert.Equal(t, 1, s.count())
		assert.Equal(t, 5*time.Second, time.Since(start))
		assert.EqualError(t, err, "context canceled while waiting to retry: jar: rate limited: jar: 429: later")
	})
}

// A cancelled context may have a deadline too. The call is reported as the
// one that ended it, not as one that ran out of time.
func TestRetry_cancelledBeforeDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "20"}, {status: 200}}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		time.AfterFunc(5*time.Second, cancel)

		_, err := lookUp(ctx, clientOver(t, s))

		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 1, s.count())
	})
}

// A context that ended during the attempt is reported as it ended: a
// cancelled call is not one that ran out of time, however long the pause
// would have been.
func TestRetry_contextEndedDuringAttempt(t *testing.T) {
	for name, tc := range map[string]struct {
		cancel bool
		want   error
		not    error
	}{
		"cancelled": {cancel: true, want: context.Canceled, not: context.DeadlineExceeded},
		"timed out": {want: context.DeadlineExceeded, not: context.Canceled},
	} {
		for _, retryAfter := range []string{"2", "20"} {
			t.Run(name+", Retry-After "+retryAfter, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := &scriptedBank{steps: []bankStep{{status: 503, retryAfter: retryAfter}}}
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					s.before = func() {
						if tc.cancel {
							cancel()
							return
						}
						time.Sleep(11 * time.Second)
					}

					_, err := lookUp(ctx, clientOver(t, s))

					require.ErrorIs(t, err, tc.want)
					require.NotErrorIs(t, err, tc.not)
					var apiErr *jar.APIError
					require.ErrorAs(t, err, &apiErr)
					assert.Equal(t, 503, apiErr.StatusCode)
					assert.Equal(t, 1, s.count())
				})
			})
		}
	}
}

// hangingBank is a transport that never answers: a request waits until its
// context ends, as one does on a connection that has gone quiet.
type hangingBank struct{ calls atomic.Int32 }

func (h *hangingBank) RoundTrip(r *http.Request) (*http.Response, error) {
	h.calls.Add(1)
	<-r.Context().Done()

	return nil, r.Context().Err()
}

// The request carries the caller's context, so a context that ends while
// the request is in flight ends the call at once, with its own error and
// without another attempt. The client's own timeout is 60 s, far past the
// 2 s of the context, so a request that ignored the context would show in
// the time taken.
func TestRetry_contextEndsWhileRequestIsInFlight(t *testing.T) {
	calls := map[string]func(context.Context, *jar.Client) error{
		"ByLongID": func(ctx context.Context, c *jar.Client) error {
			_, err := c.ByLongID(ctx, "abc123")

			return err
		},
		"ByShortID": func(ctx context.Context, c *jar.Client) error {
			_, err := c.ByShortID(ctx, "shortXY")

			return err
		},
	}
	for callName, call := range calls {
		for name, tc := range map[string]struct {
			cancel bool
			want   error
			not    error
		}{
			"cancelled": {cancel: true, want: context.Canceled, not: context.DeadlineExceeded},
			"timed out": {want: context.DeadlineExceeded, not: context.Canceled},
		} {
			t.Run(callName+", "+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					h := &hangingBank{}
					c, err := jar.New(jar.WithHTTPClient(&http.Client{Transport: h, Timeout: 15 * time.Second}))
					require.NoError(t, err)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if tc.cancel {
						time.AfterFunc(2*time.Second, cancel)
					} else {
						var stop context.CancelFunc
						ctx, stop = context.WithTimeout(ctx, 2*time.Second)
						defer stop()
					}
					start := time.Now()

					err = call(ctx, c)

					require.ErrorIs(t, err, tc.want)
					require.NotErrorIs(t, err, tc.not)
					assert.NotContains(t, err.Error(), "retry", "no pause was begun")
					assert.EqualValues(t, 1, h.calls.Load())
					assert.Equal(t, 2*time.Second, time.Since(start))
				})
			})
		}
	}
}

// With a bank that never recovers the call ends after the bound the godoc
// gives, and not before.
func TestRetry_longestWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "30"}}}
		start := time.Now()

		_, err := lookUp(t.Context(), clientOver(t, s))

		require.ErrorIs(t, err, jar.ErrRateLimited)
		assert.Equal(t, 3, s.count())
		assert.Equal(t, time.Minute, time.Since(start))
	})
}

// A client is shared between goroutines, and the retries keep no state
// of their own.
func TestRetry_concurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 503}, {status: 200}}}
		c := clientOver(t, s)
		var wg sync.WaitGroup
		var failed atomic.Int32
		for range 8 {
			wg.Go(func() {
				if _, err := lookUp(t.Context(), c); err != nil {
					failed.Add(1)
				}
			})
		}
		wg.Wait()

		// The first request gets the 503 and every other the jar: one call
		// retries once, the other seven are answered the first time.
		assert.Equal(t, 9, s.count())
		assert.Zero(t, failed.Load())
	})
}

// The same, over a real connection: a 503 first, then the jar.
func TestRetry_overTheWire(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"errorDescription":"later"}`))
			return
		}
		_, _ = w.Write([]byte(jarAnswer))
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL))
	require.NoError(t, err)

	info, err := lookUp(t.Context(), c)

	require.NoError(t, err)
	assert.Equal(t, "abc123", info.JarID)
	assert.EqualValues(t, 2, hits.Load())
}

func TestRetry_overTheWireOff(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, err)

	_, err = lookUp(t.Context(), c)

	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 503, apiErr.StatusCode)
	assert.EqualValues(t, 1, hits.Load())
}
