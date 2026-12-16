package business

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// newRetryingClient serves the statuses in order, one per request, and
// retries transient failures.
func newRetryingClient(t *testing.T, statuses ...int) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1))
		status := statuses[min(n, len(statuses))-1]
		w.WriteHeader(status)
		if status != http.StatusNoContent {
			_, _ = w.Write([]byte(`{"errorDescription":"x"}`))
		}
	}))
	t.Cleanup(srv.Close)
	c := New("t", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond))

	return c, &calls
}

type deleteCall struct {
	name string
	ok   int // the success status
	call func(context.Context, *Client) error
}

var singleDeletes = []deleteCall{
	{"DeleteContact", http.StatusOK, func(ctx context.Context, c *Client) error {
		return c.DeleteContact(ctx, "c-1")
	}},
	{"DeletePayslips", http.StatusNoContent, func(ctx context.Context, c *Client) error {
		return c.DeletePayslips(ctx, &DeletePayslipsRequest{Period: "2026-01", Identifications: []string{"1"}})
	}},
	{"DeleteImport", http.StatusNoContent, func(ctx context.Context, c *Client) error {
		return c.DeleteImport(ctx, "2026-01")
	}},
}

// B9: the first attempt was applied, a proxy answered 502, and the
// retry found nothing to delete. That is the delete succeeding.
func TestDelete_retried404IsSuccess(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := newRetryingClient(t, http.StatusBadGateway, http.StatusNotFound)
			require.NoError(t, tc.call(context.Background(), c))
			assert.Equal(t, int32(2), calls.Load())
		})
	}
}

// A 404 on the first attempt is still an error: nothing was deleted by
// this call.
func TestDelete_first404IsError(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := newRetryingClient(t, http.StatusNotFound)
			err := tc.call(context.Background(), c)
			assert.ErrorIs(t, err, monobank.ErrNotFound)
			assert.NotErrorIs(t, err, ErrOutcomeUnknown)
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}

func TestDelete_retriedSuccess(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := newRetryingClient(t, http.StatusServiceUnavailable, tc.ok)
			require.NoError(t, tc.call(context.Background(), c))
			assert.Equal(t, int32(2), calls.Load())
		})
	}
}

// Other errors after a retry are passed on as they are.
func TestDelete_retriedOtherErrorIsKept(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newRetryingClient(t, http.StatusBadGateway, http.StatusBadRequest)
			err := tc.call(context.Background(), c)
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		})
	}
}

// B9, batch: a 404 on the retry may mean the first attempt deleted the
// contacts or that an id never existed, so the caller is told the
// outcome is unknown rather than given a plain 404 or a success.
func TestDeleteContactsBatch_retried404IsUnknown(t *testing.T) {
	c, calls := newRetryingClient(t, http.StatusGatewayTimeout, http.StatusNotFound)
	err := c.DeleteContactsBatch(context.Background(), []string{"a", "b"})
	assert.ErrorIs(t, err, ErrOutcomeUnknown)
	assert.ErrorIs(t, err, monobank.ErrNotFound, "the bank's answer is kept")
	var apiErr *monobank.APIError
	assert.True(t, errors.As(err, &apiErr))
	assert.Equal(t, int32(2), calls.Load())
}

func TestDeleteContactsBatch_first404IsNotFound(t *testing.T) {
	c, _ := newRetryingClient(t, http.StatusNotFound)
	err := c.DeleteContactsBatch(context.Background(), []string{"a"})
	assert.ErrorIs(t, err, monobank.ErrNotFound)
	assert.NotErrorIs(t, err, ErrOutcomeUnknown)
}

// The body of a retried batch delete is sent again in full.
func TestDeleteContactsBatch_retrySendsBody(t *testing.T) {
	var bodies []string
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 128)
		n, _ := r.Body.Read(buf)
		bodies = append(bodies, string(buf[:n]))
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)

			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	c := New("t", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond))

	require.NoError(t, c.DeleteContactsBatch(context.Background(), []string{"a", "b"}))
	require.Len(t, bodies, 2)
	assert.Equal(t, `{"ids":["a","b"]}`, bodies[0])
	assert.Equal(t, bodies[0], bodies[1])
}
