package personal

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The spec: webHookUrl is required, and an empty string switches the
// webhook off. The body is read as raw JSON, so an omitted field cannot
// pass for an empty one.
func TestDeleteWebHook(t *testing.T) {
	calls := 0
	c := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
		calls++
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/webhook", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"webHookUrl":""}`, string(body))
	})

	require.NoError(t, c.DeleteWebHook(context.Background()))
	assert.Equal(t, 1, calls)
}

func TestDeleteWebHook_bankError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errorDescription":"Forbidden"}`))
	})

	err := c.DeleteWebHook(context.Background())
	require.ErrorIs(t, err, monobank.ErrForbidden)
}
