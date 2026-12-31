package monobank

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
)

// The numbers in this file are written out, not taken from retry.Default:
// they are the documented defaults, the same as in monobank-rs (3 attempts,
// 500 ms, 30 s).

// scripted answers the i-th call with the i-th step, and later calls with
// the last one. It keeps when each call came and the body it carried.
type scripted struct {
	steps  []scriptedStep
	at     []time.Time
	bodies []string
}

type scriptedStep struct {
	status     int
	retryAfter string
}

func (s *scripted) Do(r *http.Request) (*http.Response, error) {
	step := s.steps[min(len(s.at), len(s.steps)-1)]
	s.at = append(s.at, time.Now())
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		s.bodies = append(s.bodies, string(b))
	}
	h := http.Header{}
	if step.retryAfter != "" {
		h.Set("Retry-After", step.retryAfter)
	}

	body := `{}`
	if step.status >= http.StatusBadRequest {
		body = `{"errorDescription":"later"}`
	}

	return &http.Response{
		StatusCode: step.status, Header: h, ContentLength: -1,
		Body: io.NopCloser(strings.NewReader(body)), Request: r,
	}, nil
}

func (s *scripted) pauses() []time.Duration {
	var out []time.Duration
	for i := 1; i < len(s.at); i++ {
		out = append(out, s.at[i].Sub(s.at[i-1]))
	}

	return out
}

func TestDefaultRetry_succeedsAfterTransientStatus(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusNotImplemented, http.StatusServiceUnavailable, 599} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &scripted{steps: []scriptedStep{{status: status}, {status: 200}}}

				require.NoError(t, New(WithHTTPDoer(d)).Do(getReq(t), nil))
				assert.Len(t, d.at, 2)
			})
		})
	}
}

func TestDefaultRetry_waitsForShortRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &scripted{steps: []scriptedStep{{status: 429, retryAfter: "2"}, {status: 200}}}

		require.NoError(t, New(WithHTTPDoer(d)).Do(getReq(t), nil))
		assert.Equal(t, []time.Duration{2 * time.Second}, d.pauses())
	})
}

// A wait of exactly the maximum is slept; a second more is not.
func TestDefaultRetry_maximumWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &scripted{steps: []scriptedStep{{status: 429, retryAfter: "30"}, {status: 200}}}

		require.NoError(t, New(WithHTTPDoer(d)).Do(getReq(t), nil))
		assert.Equal(t, []time.Duration{30 * time.Second}, d.pauses())
	})
	synctest.Test(t, func(t *testing.T) {
		d := &scripted{steps: []scriptedStep{{status: 429, retryAfter: "31"}, {status: 200}}}
		start := time.Now()

		err := New(WithHTTPDoer(d)).Do(getReq(t), nil)

		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, 31*time.Second, apiErr.RetryAfter)
		assert.Len(t, d.at, 1)
		assert.Zero(t, time.Since(start))
	})
}

// Three attempts. The pauses grow from 500 ms, each cut by jitter to
// between a half and the whole.
func TestDefaultRetry_attemptsAndPauses(t *testing.T) {
	for name, opts := range map[string][]Option{
		"no option":     nil,
		"attempts 0":    {WithRetry(0, 0, 0)},
		"0 after own":   {WithRetry(7, time.Minute, time.Hour), WithRetry(0, 0, 0)},
		"three spelled": {WithRetry(3, 500*time.Millisecond, 30*time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &scripted{steps: []scriptedStep{{status: 503}}}
				start := time.Now()

				err := New(append(opts, WithHTTPDoer(d))...).Do(getReq(t), nil)

				var apiErr *APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, 503, apiErr.StatusCode)
				p := d.pauses()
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

// Statuses that are answers, not accidents, still end the call at once.
func TestDefaultRetry_permanentStatusOnce(t *testing.T) {
	for _, status := range []int{302, 400, 401, 403, 404, 408, 499} {
		d := &scripted{steps: []scriptedStep{{status: status}}}
		require.Error(t, New(WithHTTPDoer(d)).Do(getReq(t), nil))
		assert.Len(t, d.at, 1, "status %d", status)
	}
}

// The default does not widen which requests may be repeated.
func TestDefaultRetry_methodRule(t *testing.T) {
	for name, tc := range map[string]struct {
		method string
		key    bool
		marked bool
		calls  int
	}{
		"GET":             {method: http.MethodGet, calls: 3},
		"DELETE":          {method: http.MethodDelete, calls: 3},
		"POST":            {method: http.MethodPost, calls: 1},
		"PATCH":           {method: http.MethodPatch, calls: 1},
		"POST with key":   {method: http.MethodPost, key: true, calls: 3},
		"PATCH with key":  {method: http.MethodPatch, key: true, calls: 3},
		"marked GET":      {method: http.MethodGet, marked: true, calls: 1},
		"marked with key": {method: http.MethodPost, key: true, marked: true, calls: 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.marked {
					ctx = noretry.With(ctx)
				}
				// A reader net/http cannot reopen by itself.
				body := io.MultiReader(strings.NewReader(`{"a":1}`))
				req, err := http.NewRequestWithContext(ctx, tc.method, "/x", body)
				require.NoError(t, err)
				if tc.key {
					req.Header.Set("Idempotency-Key", "k-1")
				}
				d := &scripted{steps: []scriptedStep{{status: 502}}}

				require.Error(t, New(WithHTTPDoer(d)).Do(req, nil))

				require.Len(t, d.bodies, tc.calls)
				for _, b := range d.bodies {
					assert.Equal(t, `{"a":1}`, b, "every attempt carries the whole body")
				}
			})
		})
	}
}

func TestWithRetry_oneTurnsRetriesOff(t *testing.T) {
	for _, attempts := range []int{1, -1} {
		synctest.Test(t, func(t *testing.T) {
			d := &scripted{steps: []scriptedStep{{status: 503, retryAfter: "1"}, {status: 200}}}
			start := time.Now()

			var apiErr *APIError
			require.ErrorAs(t, New(WithHTTPDoer(d), WithRetry(attempts, 0, 0)).Do(getReq(t), nil), &apiErr)
			assert.Equal(t, 503, apiErr.StatusCode)
			assert.Len(t, d.at, 1)
			assert.Zero(t, time.Since(start))
		})
	}
}

// A pause the caller's deadline would cut short is not begun: the answer
// would be the same, only later. The error still says what the bank
// answered, not only that the time is up.
func TestDefaultRetry_deadlineBeforeEndOfPause(t *testing.T) {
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
				d := &scripted{steps: []scriptedStep{{status: 429, retryAfter: tc.retryAfter}, {status: 200}}}
				ctx := t.Context()
				if tc.deadline > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.deadline)
					defer cancel()
				}
				start := time.Now()

				err := New(WithHTTPDoer(d)).Do(getReq(t).WithContext(ctx), nil)

				assert.Equal(t, tc.elapsed, time.Since(start))
				assert.Len(t, d.at, tc.calls)
				if tc.calls == 2 {
					require.NoError(t, err)
					return
				}
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorIs(t, err, ErrTooManyRequests)
				var apiErr *APIError
				require.ErrorAs(t, err, &apiErr)
				require.NoError(t, ctx.Err(), "returned before the deadline")
			})
		})
	}
}

func TestDefaultRetry_cancelledDuringPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &scripted{steps: []scriptedStep{{status: 429, retryAfter: "20"}, {status: 200}}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(5*time.Second, cancel)
		start := time.Now()

		err := New(WithHTTPDoer(d)).Do(getReq(t).WithContext(ctx), nil)

		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, ErrTooManyRequests)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, 20*time.Second, apiErr.RetryAfter)
		assert.Len(t, d.at, 1)
		assert.Equal(t, 5*time.Second, time.Since(start))
	})
}

// A context that ended during the attempt is reported as it ended: a
// cancelled call is not one that ran out of time, however long the pause
// would have been.
func TestDefaultRetry_contextEndedDuringAttempt(t *testing.T) {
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
					d := &scripted{steps: []scriptedStep{{status: 503, retryAfter: retryAfter}}}
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					hook := func(*http.Response, error) {
						if tc.cancel {
							cancel()
							return
						}
						time.Sleep(11 * time.Second)
					}

					err := New(WithHTTPDoer(d), WithResponseHook(hook)).Do(getReq(t).WithContext(ctx), nil)

					require.ErrorIs(t, err, tc.want)
					require.NotErrorIs(t, err, tc.not)
					var apiErr *APIError
					require.ErrorAs(t, err, &apiErr)
					assert.Equal(t, 503, apiErr.StatusCode)
					assert.Len(t, d.at, 1)
				})
			})
		}
	}
}

// A retry waits for the rate limiter too, and a context that ends there
// must not hide the answer that caused the retry.
func TestDefaultRetry_limiterFailsBeforeRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &scripted{steps: []scriptedStep{{status: 429}, {status: 200}}}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		c := New(WithHTTPDoer(d), WithRateLimiter(NewLimiter(time.Minute, 1)))

		err := c.Do(getReq(t).WithContext(ctx), nil)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, ErrTooManyRequests)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Len(t, d.at, 1)
	})
}

type limiterFunc func() error

func (f limiterFunc) Wait(context.Context) error { return f() }

// A limiter's own failure ends the call: it is not an answer to retry.
func TestDefaultRetry_limiterErrorEndsCall(t *testing.T) {
	errDown := errors.New("limiter down")
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run("first attempt "+method, func(t *testing.T) {
			d := &scripted{steps: []scriptedStep{{status: 200}}}
			req, err := http.NewRequest(method, "/x", http.NoBody)
			require.NoError(t, err)

			err = New(WithHTTPDoer(d), WithRateLimiter(limiterFunc(func() error { return errDown }))).Do(req, nil)

			require.ErrorIs(t, err, errDown)
			require.EqualError(t, err, errDown.Error())
			assert.Empty(t, d.at)
		})
	}
	t.Run("retry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := &scripted{steps: []scriptedStep{{status: 503}}}
			waits := 0
			lim := limiterFunc(func() error {
				if waits++; waits > 1 {
					return errDown
				}
				return nil
			})

			err := New(WithHTTPDoer(d), WithRateLimiter(lim)).Do(getReq(t), nil)

			require.ErrorIs(t, err, errDown)
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, 503, apiErr.StatusCode)
			assert.Equal(t, 2, waits)
			assert.Len(t, d.at, 1)
		})
	})
}

// The bounds the godoc of WithRetry gives for a bank that never recovers.
func TestDefaultRetry_longestWaits(t *testing.T) {
	for name, tc := range map[string]struct {
		step     scriptedStep
		spent    bool // the limiter's token went to a call just before
		from, to time.Duration
	}{
		"Retry-After of the maximum": {scriptedStep{status: 429, retryAfter: "30"}, false, time.Minute, time.Minute},
		"one a minute limiter": {scriptedStep{status: 503}, false,
			2 * time.Minute, 2*time.Minute + time.Second},
		"one a minute limiter, token just spent": {scriptedStep{status: 503}, true,
			3 * time.Minute, 3*time.Minute + time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := &scripted{steps: []scriptedStep{tc.step}}
				opts := []Option{WithHTTPDoer(d)}
				if tc.step.retryAfter == "" {
					lim := NewLimiter(time.Minute, 1)
					if tc.spent {
						require.NoError(t, lim.Wait(t.Context()))
					}
					opts = append(opts, WithRateLimiter(lim))
				}
				start := time.Now()

				require.Error(t, New(opts...).Do(getReq(t), nil))

				assert.Len(t, d.at, 3)
				assert.GreaterOrEqual(t, time.Since(start), tc.from)
				assert.LessOrEqual(t, time.Since(start), tc.to)
			})
		})
	}
}
