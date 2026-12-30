package monobank

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadPostMarkNotInherited(t *testing.T) {
	var reads, writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/write" {
			writes.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reads.Add(1)
	}))
	t.Cleanup(srv.Close)
	var c Client
	var writeErr error
	c = New(
		WithBaseURL(srv.URL),
		WithRetry(3, time.Millisecond, time.Millisecond),
		WithRequestHook(func(r *http.Request) {
			if r.URL.Path != "/read" {
				return
			}
			write, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/write", nil)
			if !assert.NoError(t, err) {
				return
			}
			writeErr = c.Do(write, nil)
		}),
	)
	ctx, tracker := notsent.Track(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/read", nil)
	require.NoError(t, err)
	readpost.Mark(req)

	require.NoError(t, c.Do(req, nil))
	require.Error(t, writeErr)
	assert.EqualValues(t, 1, reads.Load())
	assert.EqualValues(t, 1, writes.Load())
	assert.True(t, tracker.Unsettled())
}
