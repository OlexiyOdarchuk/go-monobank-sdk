package corporate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestRenameCancel(t *testing.T) {
	const response = `{
		"canRename":true,"contactPerson":"Test","description":"demo","email":"test@example.org",
		"permissionsPending":"j","permissionsWhitelist":"sp","phone":"123","status":"Approved",
		"permissionRequest":{"cause":"text","created":"a","granted":"p","id":"1",
			"requested":"sp","resolvedAt":"b","status":"partial"},
		"renameRequest":{"cause":"note","created":"a","id":"2","modified":"b",
			"name":"New","oldName":"Old","resolvedAt":"c","status":"canceled"}
	}`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/corp/rename/cancel", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Empty(t, body)
		_, _ = w.Write([]byte(response))
	})
	out, err := c.RenameCancel(context.Background())
	require.NoError(t, err)
	require.NotNil(t, out.RenameRequest)
	assert.Equal(t, "canceled", out.RenameRequest.Status)
	body, err := json.Marshal(out)
	require.NoError(t, err)
	assert.JSONEq(t, response, string(body))
}

func TestRenameCancel_noPendingRequest(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"no pending request"}`))
	})
	out, err := c.RenameCancel(context.Background())
	assert.Nil(t, out)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, "no pending request", apiErr.ErrorDescription)
}
