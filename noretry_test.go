package monobank

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
)

// badGateway answers 502 to every request and counts them.
func badGateway(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)

	return srv, &hits
}

// A request marked by its package reaches the server exactly once
// after a 5xx, whatever its method, even with every switch that turns
// retries on: WithRetry, WithUnsafeRetries and an Idempotency-Key.
func TestClient_Do_markedRequestIsSentOnce(t *testing.T) {
	for _, method := range []string{
		http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete,
		http.MethodOptions, http.MethodPost, http.MethodPatch,
	} {
		t.Run(method, func(t *testing.T) {
			srv, hits := badGateway(t)
			c := New(
				WithBaseURL(srv.URL),
				WithHTTPClient(srv.Client()),
				WithRetry(3, time.Millisecond, time.Millisecond),
				WithUnsafeRetries(true),
			)
			req, err := http.NewRequestWithContext(noretry.With(context.Background()),
				method, "/x", strings.NewReader(`{}`))
			require.NoError(t, err)
			req.Header.Set("Idempotency-Key", "k1")

			err = c.Do(req, nil)
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, int32(1), hits.Load())
		})
	}
}

// Without the mark the same GET is retried, so the test above fails
// for the mark and not for some other reason.
func TestClient_Do_unmarkedGetIsRetried(t *testing.T) {
	srv, hits := badGateway(t)
	c := New(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRetry(3, time.Millisecond, time.Millisecond),
	)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/x", http.NoBody)
	require.NoError(t, err)

	require.Error(t, c.Do(req, nil))
	assert.Equal(t, int32(3), hits.Load())
}

func TestShouldRetry_mark(t *testing.T) {
	c := New(WithUnsafeRetries(true))
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodPost} {
		req, err := http.NewRequestWithContext(noretry.With(context.Background()), method, "/x", http.NoBody)
		require.NoError(t, err)
		req.Header.Set("Idempotency-Key", "k1")
		assert.False(t, c.shouldRetry(req), method)
	}
}
