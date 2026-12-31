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

// The scheme is case-insensitive and a port or a query is not a reason to refuse.
func TestSaveWebhookAcceptsHTTPSVariants(t *testing.T) {
	var calls int
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	})
	for _, raw := range []string{"HTTPS://Example.org/auth", "https://example.org:8443/auth?k=v", "https://[2001:db8::1]/auth"} {
		in := testWebhook()
		in.TokenURL = raw
		require.NoError(t, c.SaveWebhook(context.Background(), &in), raw)
	}
	assert.Equal(t, 3, calls)
}

// TestSaveWebhookInvalidSettings fails when a rule is dropped: every case
// is valid but for one field, so a missing check sends the request. Each
// refusal names the field and the rule, and never repeats the value.
func TestSaveWebhookInvalidSettings(t *testing.T) {
	c, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	require.ErrorIs(t, c.SaveWebhook(context.Background(), nil), ErrNilRequest)
	for _, tc := range []struct {
		name   string
		change func(*WebhookRequest)
		field  string
		rule   string
	}{
		{"empty login", func(w *WebhookRequest) { w.Login = "" }, "Login", "empty"},
		{"empty token secret", func(w *WebhookRequest) { w.TokenSecret = "" }, "TokenSecret", "empty"},
		{"empty signing secret", func(w *WebhookRequest) { w.SigningSecret = "" }, "SigningSecret", "empty"},
		{"same secrets", func(w *WebhookRequest) { w.SigningSecret = w.TokenSecret }, "SigningSecret", "differ"},
		{"login not UTF-8", func(w *WebhookRequest) { w.Login = "private-\xff" }, "Login", "UTF-8"},
		{"token secret not UTF-8", func(w *WebhookRequest) { w.TokenSecret = "private-\xff" }, "TokenSecret", "UTF-8"},
		{"signing secret not UTF-8", func(w *WebhookRequest) { w.SigningSecret = "private-\xff" }, "SigningSecret", "UTF-8"},
		{"token URL not UTF-8", func(w *WebhookRequest) { w.TokenURL = "https://example.org/private-\xff" }, "TokenURL", "UTF-8"},
		{"hook URL not UTF-8", func(w *WebhookRequest) { w.HookURL = "https://example.org/private-\xff" }, "HookURL", "UTF-8"},
		{"empty token URL", func(w *WebhookRequest) { w.TokenURL = "" }, "TokenURL", "empty"},
		{"empty hook URL", func(w *WebhookRequest) { w.HookURL = "" }, "HookURL", "empty"},
		{"token URL unparsable", func(w *WebhookRequest) { w.TokenURL = "%private" }, "TokenURL", "parsed"},
		{"hook URL other scheme", func(w *WebhookRequest) { w.HookURL = "ftp://example.org/private-hook" }, "HookURL", "https"},
		{"token URL http", func(w *WebhookRequest) { w.TokenURL = "http://example.org/private-auth" }, "TokenURL", "https"},
		{"token URL http on loopback", func(w *WebhookRequest) { w.TokenURL = "http://localhost/private-auth" }, "TokenURL", "https"},
		{"hook URL http on loopback", func(w *WebhookRequest) { w.HookURL = "http://127.0.0.1/private-hook" }, "HookURL", "https"},
		{"token URL without host", func(w *WebhookRequest) { w.TokenURL = "https:///private-auth" }, "TokenURL", "host"},
		{"hook URL without host", func(w *WebhookRequest) { w.HookURL = "https:///private-hook" }, "HookURL", "host"},
		{"token URL userinfo", func(w *WebhookRequest) { w.TokenURL = "https://private-user@example.org/auth" }, "TokenURL", "userinfo"},
		{"hook URL userinfo", func(w *WebhookRequest) { w.HookURL = "https://private-user@example.org" }, "HookURL", "userinfo"},
		{"hook URL fragment", func(w *WebhookRequest) { w.HookURL = "https://example.org/#private-path" }, "HookURL", "fragment"},
		// u.Fragment is empty after a trailing "#", so only the raw text shows it.
		{"token URL bare #", func(w *WebhookRequest) { w.TokenURL = "https://example.org/private-auth#" }, "TokenURL", "fragment"},
		{"hook URL bare #", func(w *WebhookRequest) { w.HookURL = "https://example.org/private-hook#" }, "HookURL", "fragment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := testWebhook()
			tc.change(&in)
			err := c.SaveWebhook(context.Background(), &in)
			require.ErrorIs(t, err, ErrInvalidWebhook)
			assert.Contains(t, err.Error(), tc.field+":")
			assert.Contains(t, err.Error(), tc.rule)
			assert.NotContains(t, err.Error(), "private")
			assert.NotContains(t, err.Error(), "example.org")
		})
	}
}

// A 2xx answer other than the documented 200 does not say that the webhook is
// saved; a 204 says it without a body.
func TestSaveWebhook_otherSuccess(t *testing.T) {
	for status, saved := range map[int]bool{http.StatusNoContent: true, http.StatusAccepted: false} {
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		in := testWebhook()
		err := c.SaveWebhook(context.Background(), &in)
		if saved {
			require.NoError(t, err)

			continue
		}
		var apiErr *monobank.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, status, apiErr.StatusCode)
		assert.ErrorContains(t, err, "may have been done")
	}
}
