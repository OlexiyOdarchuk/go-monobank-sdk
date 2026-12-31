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

// ByShortID looks a jar up with a POST that the SDK treats as a read, so it
// goes through the same retry loop as ByLongID. The numbers and rules are
// written out here as in retry_test.go: 3 attempts, 500 ms, 30 s, and
// the HTTP status alone decides.

const (
	// sendAnswer is a made-up answer of send.monobank.ua for a known client id.
	sendAnswer = `{"name":"Збір","extJarId":"ext123","jarAmount":12345,"jarGoal":100000,"jarStatus":"ACTIVE"}`

	// shortIDBody is the request body for the client id "shortXY": c, clientId
	// and Pc, in this order, as the bank's own page sends them.
	shortIDBody = `{"c":"hello","clientId":"shortXY","Pc":"random"}`
)

// okShort is the bank's answer for a client id that has a jar.
var okShort = bankStep{status: http.StatusOK, body: sendAnswer}

func lookUpShort(ctx context.Context, c *jar.Client) (*jar.SendInfo, error) {
	return c.ByShortID(ctx, "shortXY")
}

func TestRetryShortID_succeedsAfterTransientStatus(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusNotImplemented, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 599} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: status}, okShort}}

				info, err := lookUpShort(t.Context(), clientOver(t, s))

				require.NoError(t, err)
				assert.Equal(t, "ext123", info.LongJarID)
				assert.Equal(t, int64(12345), info.JarAmount)
				assert.Equal(t, "Збір", info.Name)
				assert.Equal(t, 2, s.count())
				p := s.pauses()
				require.Len(t, p, 1)
				assert.GreaterOrEqual(t, p[0], 250*time.Millisecond)
				assert.LessOrEqual(t, p[0], 500*time.Millisecond)
			})
		})
	}
}

// A bank that keeps failing gets three requests, with the pauses of the
// default policy, and the caller gets the last answer as before.
func TestRetryShortID_permanentFailureMakesThreeRequests(t *testing.T) {
	for name, tc := range map[string]struct {
		step    bankStep
		text    string
		limited bool
	}{
		"503":        {bankStep{status: 503, body: `<html>unavailable</html>`}, "jar: 503", false},
		"500":        {bankStep{status: 500, body: `{"errCode":"X","errText":"boom"}`}, "jar: 500 X: boom", false},
		"500 number": {bankStep{status: 500, body: `{"errCode":7014,"errText":"boom"}`}, "jar: 500 7014: boom", false},
		"429":        {bankStep{status: 429, body: `{"errCode":"TMR","errText":"Too many requests"}`}, "jar: rate limited: jar: 429 TMR: Too many requests", true},
		"429 bare":   {bankStep{status: 429, body: `<html>429</html>`}, "jar: rate limited: jar: 429", true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{tc.step}}
				start := time.Now()

				info, err := lookUpShort(t.Context(), clientOver(t, s))

				assert.Nil(t, info)
				assert.Equal(t, 3, s.count())
				assert.EqualError(t, err, tc.text)
				assert.Equal(t, tc.limited, errors.Is(err, jar.ErrRateLimited))
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, tc.step.status, apiErr.StatusCode)
				assert.Equal(t, tc.step.body, string(apiErr.Body))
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

func TestRetryShortID_withRetryNumbers(t *testing.T) {
	t.Run("one turns retries off", func(t *testing.T) {
		for _, attempts := range []int{1, -1} {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 503, retryAfter: "1"}, okShort}}
				start := time.Now()

				info, err := lookUpShort(t.Context(), clientOver(t, s, jar.WithRetry(attempts, 0, 0)))

				assert.Nil(t, info)
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, 503, apiErr.StatusCode)
				assert.Equal(t, 1, s.count())
				assert.Zero(t, time.Since(start))
			})
		}
	})
	t.Run("five attempts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 503}}}

			_, err := lookUpShort(t.Context(), clientOver(t, s, jar.WithRetry(5, 100*time.Millisecond, time.Second)))

			require.Error(t, err)
			assert.Equal(t, 5, s.count())
		})
	})
	t.Run("zero restores the three attempts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 503}}}

			_, err := lookUpShort(t.Context(), clientOver(t, s, jar.WithRetry(7, time.Minute, time.Hour), jar.WithRetry(0, 0, 0)))

			require.Error(t, err)
			assert.Equal(t, 3, s.count())
		})
	})
	t.Run("the option of ByLongID is the one of ByShortID", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "6"}, okShort}}

			_, err := lookUpShort(t.Context(), clientOver(t, s, jar.WithRetry(3, 0, 5*time.Second)))

			require.ErrorIs(t, err, jar.ErrRateLimited)
			assert.Equal(t, 1, s.count())
		})
	})
}

// The body is a small fixed value, built again for each attempt: every
// request carries all of it, in the same words.
func TestRetryShortID_everyAttemptHasTheSameRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 503}}}

		_, err := lookUpShort(t.Context(), clientOver(t, s))

		require.Error(t, err)
		require.Equal(t, 3, s.count())
		for i, call := range s.calls {
			assert.Equal(t, http.MethodPost, call.method, "attempt %d", i)
			assert.Equal(t, "https://send.monobank.ua/api/handler", call.url, "attempt %d", i)
			assert.Equal(t, "application/json", call.accept, "attempt %d", i)
			assert.Equal(t, "application/json", call.contentType, "attempt %d", i)
			assert.Equal(t, shortIDBody, call.body, "attempt %d", i)
		}
	})
}

// The same, when the last attempt is the one that succeeds.
func TestRetryShortID_bodyOfTheLastAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 502}, {status: 429}, okShort}}

		info, err := clientOver(t, s).ByShortID(t.Context(), "a1B2")

		require.NoError(t, err)
		assert.Equal(t, "ext123", info.LongJarID)
		require.Equal(t, 3, s.count())
		for i, call := range s.calls {
			assert.Equal(t, `{"c":"hello","clientId":"a1B2","Pc":"random"}`, call.body, "attempt %d", i)
		}
	})
}

func TestRetryShortID_waitsForRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "2"}, okShort}}

		_, err := lookUpShort(t.Context(), clientOver(t, s))

		require.NoError(t, err)
		assert.Equal(t, []time.Duration{2 * time.Second}, s.pauses())
	})
	t.Run("zero still waits a little", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &scriptedBank{steps: []bankStep{{status: 503, retryAfter: "0"}, okShort}}

			_, err := lookUpShort(t.Context(), clientOver(t, s))

			require.NoError(t, err)
			assert.Equal(t, []time.Duration{50 * time.Millisecond}, s.pauses())
		})
	})
}

// A wait of exactly the maximum is slept; a longer one ends the call at
// once, with the bank's answer.
func TestRetryShortID_retryAfterAboveTheMaximumReturnsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "30"}, okShort}}

		_, err := lookUpShort(t.Context(), clientOver(t, s))

		require.NoError(t, err)
		assert.Equal(t, []time.Duration{30 * time.Second}, s.pauses())
	})
	for _, header := range []string{"31", "99999999999999999999", "86401"} {
		t.Run(header, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: header}, okShort}}
				start := time.Now()

				info, err := lookUpShort(t.Context(), clientOver(t, s))

				assert.Nil(t, info)
				require.ErrorIs(t, err, jar.ErrRateLimited)
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, 429, apiErr.StatusCode)
				assert.Equal(t, 1, s.count())
				assert.Zero(t, time.Since(start))
			})
		})
	}
}

// Statuses that are answers end the call at once. The missing jar is the
// one a caller meets: a 404 and the "invalid alias" answer are ErrNotFound.
func TestRetryShortID_permanentAnswerOnce(t *testing.T) {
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
				s := &scriptedBank{steps: []bankStep{tc.step, okShort}}

				info, err := lookUpShort(t.Context(), clientOver(t, s))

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

// A 200 is an answer whatever its body says: the code that send.monobank.ua
// words as a temporary failure, the limit code, and a body of no jar at
// all are returned as they are, with one request.
func TestRetryShortID_200AnswersAreNotRetried(t *testing.T) {
	for name, body := range map[string]string{
		"TMR":        `{"errCode":"TMR","errText":"Too many requests"}`,
		"7014":       errCode7014Body,
		"other code": `{"errCode":"7015","errText":"x"}`,
		"number":     `{"errCode":7014,"errText":"x"}`,
		"no fields":  `{}`,
		"not JSON":   `<html>`,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: 200, body: body}, okShort}}

				info, err := lookUpShort(t.Context(), clientOver(t, s))

				assert.Nil(t, info)
				require.Error(t, err)
				assert.Equal(t, 1, s.count())
			})
		})
	}
}

func TestRetryShortID_transportFailure(t *testing.T) {
	reset := errors.New("connection reset")
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{err: reset}, okShort}}

		_, err := lookUpShort(t.Context(), clientOver(t, s))

		require.NoError(t, err)
		require.Equal(t, 2, s.count())
		assert.Equal(t, s.calls[0].body, s.calls[1].body)
		assert.NotEmpty(t, s.calls[1].body)
	})
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{err: reset}}}

		_, err := lookUpShort(t.Context(), clientOver(t, s))

		require.ErrorIs(t, err, reset)
		assert.Equal(t, 3, s.count())
	})
}

// The answer's status decides, not whether its body arrived whole: a 429
// or a 5xx whose body breaks off is retried, and is the bank's answer when
// the attempts run out. Only a 200 needs its body.
func TestRetryShortID_brokenBodyOfTransientStatus(t *testing.T) {
	broken := io.ErrUnexpectedEOF
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(strconv.Itoa(status)+" then 200", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: status, body: `<html>`, bodyErr: broken}, okShort}}

				info, err := lookUpShort(t.Context(), clientOver(t, s))

				require.NoError(t, err)
				assert.Equal(t, "ext123", info.LongJarID)
				assert.Equal(t, 2, s.count())
			})
		})
		t.Run(strconv.Itoa(status)+" every time", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: []bankStep{{status: status, body: `<html>`, bodyErr: broken}}}

				info, err := lookUpShort(t.Context(), clientOver(t, s))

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

// A 200 whose body breaks off has no jar to return: it is a failed read,
// and is repeated as one.
func TestRetryShortID_brokenBodyOf200IsAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 200, body: `{"extJarId"`, bodyErr: io.ErrUnexpectedEOF}}}

		info, err := lookUpShort(t.Context(), clientOver(t, s))

		assert.Nil(t, info)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.ErrorContains(t, err, "jar: read response body")
		assert.Equal(t, 3, s.count())
	})
}

// Every attempt closes its response body, whatever the answer was.
func TestRetryShortID_everyBodyIsClosed(t *testing.T) {
	for name, steps := range map[string][]bankStep{
		"success":                   {okShort},
		"transient then success":    {{status: 503}, {status: 429}, okShort},
		"transient every time":      {{status: 503}},
		"transient with long wait":  {{status: 429, retryAfter: "31"}},
		"not found":                 {{status: 404}},
		"other status":              {{status: 400}},
		"200 that reports an error": {{status: 200, body: `{"errCode":"TMR"}`}},
		"broken body":               {{status: 503, bodyErr: io.ErrUnexpectedEOF}, {status: 200, body: sendAnswer, bodyErr: io.ErrUnexpectedEOF}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &scriptedBank{steps: steps}

				_, _ = lookUpShort(t.Context(), clientOver(t, s))

				require.Positive(t, s.count())
				assert.EqualValues(t, s.count(), s.closed.Load(), "one Close per request")
			})
		})
	}
}

func TestRetryShortID_emptyIDSendsNothing(t *testing.T) {
	s := &scriptedBank{steps: []bankStep{okShort}}

	_, err := clientOver(t, s).ByShortID(t.Context(), "")

	require.ErrorIs(t, err, jar.ErrEmptyClientID)
	assert.Zero(t, s.count())
}

// A pause the caller's deadline would cut short is not begun, and the error
// says what the bank answered.
func TestRetryShortID_deadlineBeforeEndOfPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "20"}, okShort}}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()

		info, err := lookUpShort(ctx, clientOver(t, s))

		assert.Nil(t, info)
		assert.Zero(t, time.Since(start))
		assert.Equal(t, 1, s.count())
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, jar.ErrRateLimited)
		assert.EqualError(t, err, "context deadline exceeded while waiting to retry: jar: rate limited: jar: 429: later")
	})
}

func TestRetryShortID_cancelledDuringPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 429, retryAfter: "20"}, okShort}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(5*time.Second, cancel)
		start := time.Now()

		info, err := lookUpShort(ctx, clientOver(t, s))

		assert.Nil(t, info)
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, jar.ErrRateLimited)
		assert.Equal(t, 1, s.count())
		assert.Equal(t, 5*time.Second, time.Since(start))
		assert.EqualError(t, err, "context canceled while waiting to retry: jar: rate limited: jar: 429: later")
	})
}

// A client is shared between goroutines, and each attempt builds its own
// request, so no two calls share a body.
func TestRetryShortID_concurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scriptedBank{steps: []bankStep{{status: 503}, okShort}}
		c := clientOver(t, s)
		var wg sync.WaitGroup
		var failed atomic.Int32
		for range 8 {
			wg.Go(func() {
				if _, err := lookUpShort(t.Context(), c); err != nil {
					failed.Add(1)
				}
			})
		}
		wg.Wait()

		// The first request gets the 503 and every other the jar.
		assert.Equal(t, 9, s.count())
		assert.Zero(t, failed.Load())
		for i, call := range s.calls {
			assert.Equal(t, shortIDBody, call.body, "request %d", i)
		}
	})
}

// The same over a real connection, where the transport reads each body for
// real: a 503 first, then the jar, and the same body both times.
func TestRetryShortID_overTheWire(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type")+" "+string(got))
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"errorDescription":"later"}`))
			return
		}
		_, _ = w.Write([]byte(sendAnswer))
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithSendBaseURL(srv.URL))
	require.NoError(t, err)

	info, err := lookUpShort(t.Context(), c)

	require.NoError(t, err)
	assert.Equal(t, "ext123", info.LongJarID)
	const want = "POST /api/handler application/json " + shortIDBody
	assert.Equal(t, []string{want, want}, bodies)
}

func TestRetryShortID_overTheWireOff(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithSendBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, err)

	_, err = lookUpShort(t.Context(), c)

	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 503, apiErr.StatusCode)
	assert.EqualValues(t, 1, hits.Load())
}

// A bank that keeps failing over a real connection: three requests, the
// pauses short because the answer asks for none.
func TestRetryShortID_overTheWireThreeRequests(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithSendBaseURL(srv.URL))
	require.NoError(t, err)

	_, err = lookUpShort(t.Context(), c)

	var apiErr *jar.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 502, apiErr.StatusCode)
	assert.EqualValues(t, 3, hits.Load())
}

// The body of every attempt can be read again: the request keeps the
// GetBody that http.NewRequest gives a request with a bytes.Reader body,
// and it returns the same bytes each time.
func TestRetryShortID_bodyCanBeReadAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts, withGetBody int
		var again []string
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			attempts++
			if r.GetBody != nil {
				withGetBody++
				rc, err := r.GetBody()
				if err != nil {
					return nil, err
				}
				b, err := io.ReadAll(rc)
				_ = rc.Close()
				if err != nil {
					return nil, err
				}
				again = append(again, string(b))
			}

			return &http.Response{
				StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, ContentLength: -1,
				Body: io.NopCloser(strings.NewReader(`{"errorDescription":"later"}`)), Request: r,
			}, nil
		})
		c, err := jar.New(jar.WithHTTPClient(&http.Client{Transport: rt}))
		require.NoError(t, err)

		_, err = lookUpShort(t.Context(), c)

		require.Error(t, err)
		assert.Equal(t, 3, attempts)
		assert.Equal(t, 3, withGetBody, "every attempt has a GetBody")
		assert.Equal(t, []string{shortIDBody, shortIDBody, shortIDBody}, again)
	})
}
