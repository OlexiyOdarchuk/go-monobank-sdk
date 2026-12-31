package monobank

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/limitkey"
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
	assert.False(t, tracker.Unsettled(), "the write is not a part of the read")
}

// A route key makes the client send a new *http.Request. The read mark must
// survive that, and a POST without it must not get one.
func TestRoutedPostIsRetriedOnlyWithTheMark(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark bool
		want int32
	}{{"marked", true, 3}, {"not marked", false, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)
			c := New(WithBaseURL(srv.URL), WithRetry(3, time.Millisecond, time.Millisecond))
			req, err := http.NewRequestWithContext(limitkey.With(t.Context(), "route"), http.MethodPost, "/x", nil)
			require.NoError(t, err)
			if tc.mark {
				readpost.Mark(req)
			}

			require.Error(t, c.Do(req, nil))
			assert.Equal(t, tc.want, calls.Load())
		})
	}
}
