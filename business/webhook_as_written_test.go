package business

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurltest"
)

// Both addresses are refused when they may be read as another, and are sent
// byte for byte otherwise.
func TestSaveWebhook_addressIsSentAsWrittenOrRefused(t *testing.T) {
	for field, set := range map[string]func(*WebhookRequest, string){
		"TokenURL": func(w *WebhookRequest, raw string) { w.TokenURL = raw },
		"HookURL":  func(w *WebhookRequest, raw string) { w.HookURL = raw },
	} {
		t.Run(field, func(t *testing.T) {
			sent := make(chan WebhookRequest, 8) // the server sends on its own goroutine
			c, _ := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
				var in WebhookRequest
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&in))
				sent <- in
			})
			for _, tc := range webhookurltest.Refused {
				in := testWebhook()
				set(&in, tc.URL)
				err := c.SaveWebhook(context.Background(), &in)
				require.ErrorIs(t, err, ErrInvalidWebhook, tc.Name)
				assert.ErrorContains(t, err, field+": ", tc.Name)
				assert.ErrorContains(t, err, tc.Rule, tc.Name)
				assert.NotContains(t, err.Error(), webhookurltest.Secret, tc.Name)
			}
			assert.Empty(t, sent)

			for _, tc := range slices.Concat(webhookurltest.Allowed, webhookurltest.AllowedNonASCII) {
				in := testWebhook()
				set(&in, tc.URL)
				require.NoError(t, c.SaveWebhook(context.Background(), &in), tc.Name)
				require.Len(t, sent, 1, tc.Name)
				assert.Equal(t, in, <-sent, tc.Name)
			}
		})
	}
}
