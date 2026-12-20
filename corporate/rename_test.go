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

func TestRename(t *testing.T) {
	m := newSigningMaker(t)
	h, seen := verifyingServer(m, func(r *http.Request) string {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/corp/rename", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Nil(t, r.Header.Values("X-Request-Id"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"name":"ТОВ \"Тест\""}`, string(body))
		return `{"renameRequest":{"name":"ТОВ \"Тест\"","status":"waitSign"}}`
	})
	c := newSignedClient(t, m.maker, h)
	out, err := c.Rename(context.Background(), `ТОВ "Тест"`)
	require.NoError(t, err)
	require.NotNil(t, out.RenameRequest)
	assert.Equal(t, "waitSign", out.RenameRequest.Status)
	assert.Equal(t, `ТОВ "Тест"`, out.RenameRequest.Name)
	require.Len(t, seen(), 1)
	assert.True(t, seen()[0].verified)
	assert.Equal(t, m.maker.KeyID, seen()[0].keyID)
}

func TestRenameRefused(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"rename pending"}`))
	})
	out, err := c.Rename(context.Background(), "Test")
	assert.Nil(t, out)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
}
