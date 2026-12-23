package monobank

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
)

// The numbers in this file are written out, not taken from defaultRetry:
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

	return &http.Response{
		StatusCode: step.status, Header: h, ContentLength: -1,
		Body: io.NopCloser(strings.NewReader(`{"errorDescription":"later"}`)), Request: r,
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
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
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

// With retries on by default, a caller with a short deadline would
// otherwise see only the deadline where it used to see the bank's answer.
func TestDefaultRetry_contextEndsDuringPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &scripted{steps: []scriptedStep{{status: 429, retryAfter: "20"}, {status: 200}}}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		start := time.Now()

		err := New(WithHTTPDoer(d)).Do(getReq(t).WithContext(ctx), nil)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, ErrTooManyRequests)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, 20*time.Second, apiErr.RetryAfter)
		assert.Len(t, d.at, 1)
		assert.Equal(t, 5*time.Second, time.Since(start))
	})
}
