package corporate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestRevokeGrant(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/corp/grants/revoke", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Nil(t, r.Header.Values("X-Request-Id"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"requestId":"rq-1"}`, string(body))
		_, _ = w.Write([]byte(`{"requestId":"rq-1","expiresAt":"2026-12-20T10:00:00Z"}`))
	})
	out, err := c.RevokeGrant(context.Background(), "rq-1")
	require.NoError(t, err)
	assert.Equal(t, "rq-1", out.RequestID)
	assert.Equal(t, "2026-12-20T10:00:00Z", out.ExpiresAt)
}

func TestRevokeGrant_inactive(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"grant is not active"}`))
	})
	out, err := c.RevokeGrant(context.Background(), "rq-1")
	assert.Nil(t, out)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, "grant is not active", apiErr.ErrorDescription)
}

// A 503 can arrive after the bank has revoked the grant, so RevokeGrant
// is sent once, also with WithUnsafeRetries, which covers POST.
func TestRevokeGrant_sentOnce(t *testing.T) {
	for _, unsafe := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsafe=%t", unsafe), func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/personal/corp/grants/revoke", r.URL.Path)
				n.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)
			c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
			require.NoError(t, err)

			out, err := c.RevokeGrant(context.Background(), "rq-1")
			assert.Nil(t, out)
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}
