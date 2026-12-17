package monobank

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sleepLog replaces the retry sleep, so the tests see each pause
// without waiting for it.
type sleepLog struct {
	mu     sync.Mutex
	sleeps []time.Duration
}

func (s *sleepLog) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.sleeps = append(s.sleeps, d)
	s.mu.Unlock()

	return ctx.Err()
}

// answering returns a doer that answers with status and header h, and
// counts the calls.
func answering(status int, h http.Header, calls *int) HTTPDoer {
	return doerFunc(func(r *http.Request) (*http.Response, error) {
		*calls++

		return &http.Response{
			StatusCode: status, Header: h.Clone(), ContentLength: -1,
			Body: io.NopCloser(strings.NewReader(`{"errorDescription":"Too many requests"}`)), Request: r,
		}, nil
	})
}

func retryClient(doer HTTPDoer, attempts int, maxDelay time.Duration, sl *sleepLog) Client {
	c := New(WithHTTPDoer(doer), WithRetry(attempts, 100*time.Millisecond, maxDelay))
	c.retry.sleep = sl.sleep

	return c
}

const (
	hdrRetryAfter   = "Retry-After"
	hdrCorpRetryAft = "X-Rate-Limit-Retry-After-Seconds"
)

// K8: a server that asks for a longer wait than the cap is not retried
// sooner; the error comes back at once, with the requested wait.
func TestRetry_hintAboveCapStops(t *testing.T) {
	for name, h := range map[string]http.Header{
		hdrRetryAfter:   {hdrRetryAfter: {"60"}},
		hdrCorpRetryAft: {hdrCorpRetryAft: {"60"}},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			sl := &sleepLog{}
			c := retryClient(answering(http.StatusTooManyRequests, h, &calls), 4, 30*time.Second, sl)

			err := c.Do(getReq(t), nil)

			require.ErrorIs(t, err, ErrTooManyRequests)
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, time.Minute, apiErr.RetryAfter)
			assert.Equal(t, 1, calls)
			assert.Empty(t, sl.sleeps)
		})
	}
}

// K8: a hint within the cap is honored as before.
func TestRetry_hintWithinCapHonored(t *testing.T) {
	calls := 0
	sl := &sleepLog{}
	c := retryClient(answering(http.StatusServiceUnavailable, http.Header{hdrRetryAfter: {"2"}}, &calls), 3, 30*time.Second, sl)

	var apiErr *APIError
	require.ErrorAs(t, c.Do(getReq(t), nil), &apiErr)
	assert.Equal(t, 2*time.Second, apiErr.RetryAfter)
	assert.Equal(t, 3, calls)
	assert.Equal(t, []time.Duration{2 * time.Second, 2 * time.Second}, sl.sleeps)
}

// K8: "Retry-After: 0" or a date in the past does not give back-to-back
// attempts.
func TestRetry_zeroHintKeepsMinimumPause(t *testing.T) {
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	for name, v := range map[string]string{"zero": "0", "past date": past} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			sl := &sleepLog{}
			c := retryClient(answering(http.StatusServiceUnavailable, http.Header{hdrRetryAfter: {v}}, &calls), 3, 30*time.Second, sl)

			require.Error(t, c.Do(getReq(t), nil))
			assert.Equal(t, 3, calls)
			require.Len(t, sl.sleeps, 2)
			for _, d := range sl.sleeps {
				assert.GreaterOrEqual(t, d, minRetryPause)
			}
		})
	}
}

// A Retry-After that cannot be read does not hide corp-api's header.
func TestParseRetryAfter_unparseableFallsBack(t *testing.T) {
	for _, v := range []string{"soon", "-3", "1.5", "-99999999999999999999", "99999999999999999999s"} {
		t.Run(v, func(t *testing.T) {
			h := http.Header{}
			h.Set(hdrRetryAfter, v)
			assert.Equal(t, noRetryAfter, parseRetryAfter(h), "no second header")

			h.Set(hdrCorpRetryAft, "7")
			assert.Equal(t, 7*time.Second, parseRetryAfter(h), "with the second header")
		})
	}
}

// Seconds that do not fit in an int are a wait above the cap, not a
// missing header.
func TestParseRetryAfter_outOfRangeIsCapped(t *testing.T) {
	for _, name := range []string{hdrRetryAfter, hdrCorpRetryAft} {
		for _, v := range []string{"9223372036854775808", "99999999999999999999", "+99999999999999999999"} {
			t.Run(name+"/"+v, func(t *testing.T) {
				h := http.Header{}
				h.Set(name, v)
				assert.Equal(t, maxRetryAfter, parseRetryAfter(h))
			})
		}
	}

	t.Run("wins over the corp-api header", func(t *testing.T) {
		h := http.Header{}
		h.Set(hdrRetryAfter, "99999999999999999999")
		h.Set(hdrCorpRetryAft, "7")
		assert.Equal(t, maxRetryAfter, parseRetryAfter(h))
	})
}

func TestRetry_hintReadCorrectlyStopsAboveCap(t *testing.T) {
	for name, tc := range map[string]struct {
		header http.Header
		want   time.Duration
	}{
		"unparseable Retry-After": {http.Header{hdrRetryAfter: {"soon"}, hdrCorpRetryAft: {"60"}}, time.Minute},
		"out of range":            {http.Header{hdrRetryAfter: {"99999999999999999999"}}, maxRetryAfter},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			sl := &sleepLog{}
			c := retryClient(answering(http.StatusTooManyRequests, tc.header, &calls), 4, 30*time.Second, sl)

			var apiErr *APIError
			require.ErrorAs(t, c.Do(getReq(t), nil), &apiErr)
			assert.Equal(t, tc.want, apiErr.RetryAfter)
			assert.Equal(t, 1, calls)
			assert.Empty(t, sl.sleeps)
		})
	}
}

// A hint taken from the second header does not make POST or PATCH
// retryable.
func TestRetry_fallbackHintKeepsMethodRule(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			calls := 0
			sl := &sleepLog{}
			h := http.Header{hdrRetryAfter: {"soon"}, hdrCorpRetryAft: {"2"}}
			c := retryClient(answering(http.StatusTooManyRequests, h, &calls), 4, 30*time.Second, sl)

			req, err := http.NewRequest(method, "/x", http.NoBody)
			require.NoError(t, err)
			require.ErrorIs(t, c.Do(req, nil), ErrTooManyRequests)
			assert.Equal(t, 1, calls)
			assert.Empty(t, sl.sleeps)
		})
	}
}

// Without a hint, APIError.RetryAfter is zero.
func TestAPIError_RetryAfterAbsent(t *testing.T) {
	calls := 0
	c := New(WithHTTPDoer(answering(http.StatusBadRequest, http.Header{}, &calls)))

	var apiErr *APIError
	require.ErrorAs(t, c.Do(getReq(t), nil), &apiErr)
	assert.Zero(t, apiErr.RetryAfter)
}

// The pause still ends when the context does.
func TestRetry_sleepHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := sleepCtx(ctx, time.Hour)
	assert.True(t, errors.Is(err, context.Canceled))
}
