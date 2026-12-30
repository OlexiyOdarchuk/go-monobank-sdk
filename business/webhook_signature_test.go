package business

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// Every path starts after the token and the HMAC: a delivery that does not
// verify is refused whatever its body, and nothing but OnError hears of it.
func TestWebhookHandler_nothingBeforeTheSignature(t *testing.T) {
	const signature = "X-Bank-Signature"
	sign := func(secret, token, body string) http.Header {
		return monobanktest.NewBusinessWebhookSigner(t, secret, token).
			Request(t, "/", "payment.incoming", []byte(body)).Header
	}
	for name, body := range map[string]string{"payment": whSpecEvent, "unread": `{}`, "not JSON": `{oops`} {
		for forgery, header := range map[string]func() http.Header{
			"no token":      func() http.Header { h := sign(whhSecret, whhToken, body); h.Del("Authorization"); return h },
			"another token": func() http.Header { return sign(whhSecret, "another-token", body) },
			"no signature":  func() http.Header { h := sign(whhSecret, whhToken, body); h.Del(signature); return h },
			"wrong signature": func() http.Header {
				h := sign(whhSecret, whhToken, body)
				h.Set(signature, strings.Repeat("0", len(h.Get(signature))))

				return h
			},
			"of another secret":       func() http.Header { return sign("another secret", whhToken, body) },
			"valid over another body": func() http.Header { return sign(whhSecret, whhToken, body+" ") },
		} {
			t.Run(name+"/"+forgery, func(t *testing.T) {
				claims := newWhClaims()
				run := newRun(t, func(o *WebhookHandlerOptions) { o.DedupClaim = claims })
				locked := 0
				run.inflight.OnLock = func(string) { locked++ }
				srv := httptest.NewServer(run)
				defer srv.Close()
				req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
				require.NoError(t, err)
				req.Header = header()
				res, err := srv.Client().Do(req)
				require.NoError(t, err)
				require.NoError(t, res.Body.Close())
				assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
				assert.Zero(t, run.calls())
				assert.Empty(t, claims.state, "the deduper was asked")
				assert.Zero(t, locked, "the delivery took a place in the queue")
				assert.Len(t, run.reported(), 1)
			})
		}
	}
}

// OnError hears of a panic of either function, which then goes on to
// net/http.
func TestWebhookHandler_panicIsReported(t *testing.T) {
	run := newRun(t, func(o *WebhookHandlerOptions) {
		o.OnEvent = func(context.Context, *WebhookEvent) error { panic("SECRET") }
	})
	assert.PanicsWithValue(t, "SECRET", func() { run.post(t, whSpecEvent) })
	require.Len(t, run.reported(), 1)
	assert.Equal(t, "business: a function of the application panicked", run.reported()[0].Error())
}

func TestNewHandlers_refuseBlankSecrets(t *testing.T) {
	_, err := NewWebhookHandler(WebhookHandlerOptions{SigningSecrets: []string{"secret", " \t\n"}})
	require.ErrorIs(t, err, ErrInvalidWebhookHandler)
	assert.Contains(t, err.Error(), "SigningSecrets[1]: it is empty or blank")
	for field, c := range map[string]TokenCredentials{
		"Login":       {Login: "  ", TokenSecret: strings.Repeat("s", 32)},
		"TokenSecret": {Login: "l", TokenSecret: strings.Repeat(" ", 40)},
	} {
		_, err := NewTokenHandler(TokenHandlerOptions{Credentials: []TokenCredentials{c}})
		require.ErrorIs(t, err, ErrInvalidTokenHandler)
		assert.Contains(t, err.Error(), "Credentials[0]."+field+": it is empty or blank")
	}
}
