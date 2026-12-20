package business

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func testWebhook() WebhookRequest {
	return WebhookRequest{
		Login: "private-login", TokenSecret: "private-token", SigningSecret: "private-sign",
		TokenURL: "https://example.org/private-auth", HookURL: "https://example.org/private-hook",
	}
}

func TestSaveWebhook(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/ext/v1/webhooks", r.URL.Path)
		assert.Equal(t, "test-token", r.Header.Get("X-Token"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"login":"private-login","tokenSecret":"private-token","signingSecret":"private-sign",
			"tokenUrl":"https://example.org/private-auth","hookUrl":"https://example.org/private-hook"}`, string(body))
		w.WriteHeader(http.StatusOK)
	})
	in := testWebhook()
	require.NoError(t, c.SaveWebhook(context.Background(), &in))
	assert.NotContains(t, fmt.Sprintf("%v %+v %#v", in, &in, in), "private-")
	assert.NotContains(t, in.LogValue().String(), "private-")
}

func TestSaveWebhookTokenRefused(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorCode":"WEBHOOK_TOKEN_UNAUTHORIZED","errorDescription":"token rejected"}`))
	})
	in := testWebhook()
	err := c.SaveWebhook(context.Background(), &in)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, "token rejected", apiErr.ErrorDescription)
}

func TestSaveWebhookInvalidSettings(t *testing.T) {
	c, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	require.ErrorIs(t, c.SaveWebhook(context.Background(), nil), ErrNilRequest)
	for _, change := range []func(*WebhookRequest){
		func(w *WebhookRequest) { w.Login = "" },
		func(w *WebhookRequest) { w.SigningSecret = "private-\xff" },
		func(w *WebhookRequest) { w.TokenSecret = "private-\xff" },
		func(w *WebhookRequest) { w.TokenSecret = "" },
		func(w *WebhookRequest) { w.SigningSecret = "" },
		func(w *WebhookRequest) { w.SigningSecret = w.TokenSecret },
		func(w *WebhookRequest) { w.TokenURL = "http://localhost/private-auth" },
		func(w *WebhookRequest) { w.HookURL = "https://private-user@example.org" },
		func(w *WebhookRequest) { w.HookURL = "https://example.org/#private-path" },
		func(w *WebhookRequest) { w.TokenURL = "%private" },
	} {
		in := testWebhook()
		change(&in)
		err := c.SaveWebhook(context.Background(), &in)
		require.ErrorIs(t, err, ErrInvalidWebhook)
		assert.NotContains(t, err.Error(), "private")
	}
}
