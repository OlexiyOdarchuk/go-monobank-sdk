package corporate

import (
	"context"
	"io"
	"net/http"
	"testing"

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
