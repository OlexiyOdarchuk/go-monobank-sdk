package monobanktest

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The example of the corp-api documentation (tag "webhooks", "Ендпоінт
// отримання токена").
func TestBusinessTokenRequest(t *testing.T) {
	req := BusinessTokenRequest(t, "https://api.company.example/webhooks/token",
		"company-issued-client-id", "company-issued-client-secret")

	assert.Equal(t, http.MethodPost, req.Method)
	assert.Equal(t, "https://api.company.example/webhooks/token", req.URL.String())
	assert.Equal(t, http.Header{"Content-Type": {"application/json"}}, req.Header)
	const want = `{"client_id": "company-issued-client-id", "client_secret": "company-issued-client-secret"}`
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.JSONEq(t, want, string(body))

	require.NotNil(t, req.GetBody)
	again, err := req.GetBody()
	require.NoError(t, err)
	body, err = io.ReadAll(again)
	require.NoError(t, err)
	assert.JSONEq(t, want, string(body))
}

func TestBusinessTokenRequest_ValuesAreSentAsTheyAre(t *testing.T) {
	body, err := io.ReadAll(BusinessTokenRequest(t, "/token", "", "ключ <&> \"\n").Body)
	require.NoError(t, err)
	assert.JSONEq(t, `{"client_id": "", "client_secret": "ключ <&> \"\n"}`, string(body))
}

func TestBusinessTokenRequest_Refuses(t *testing.T) {
	for name, args := range map[string][3]string{
		"target":        {"://bad", "PRIVATE", "PRIVATE"},
		"client_id":     {"/token", "PRIVATE\xff", "PRIVATE"},
		"client_secret": {"/token", "PRIVATE", "PRIVATE\xff"},
	} {
		var req *http.Request
		rec := run(t, func(tb testing.TB) { req = BusinessTokenRequest(tb, args[0], args[1], args[2]) })
		assert.Nil(t, req, name)
		assert.Contains(t, rec.fatal, "monobanktest:", name)
		assert.NotContains(t, rec.fatal, "PRIVATE", name)
		assert.Positive(t, rec.helpers, name)
	}
}
