package personal

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurltest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// Every method that takes an address refuses one that may be read as
// another, and sends any other byte for byte.
func TestAddressIsSentAsWrittenOrRefused(t *testing.T) {
	for name, m := range map[string]struct {
		field   string
		invalid error
		call    func(c *Client, uri string) error
	}{
		"SetWebHook": {"webHookUrl", ErrInvalidWebHook, func(c *Client, uri string) error {
			return c.SetWebHook(context.Background(), uri)
		}},
		"SetWebHookWithFilter": {"webHookUrl", ErrInvalidWebHook, func(c *Client, uri string) error {
			return c.SetWebHookWithFilter(context.Background(), uri, json.RawMessage(`{}`))
		}},
		"CreatePayment": {"callbackUrl", ErrInvalidCallback, func(c *Client, uri string) error {
			_, err := c.CreatePayment(context.Background(), PaymentCreateRequest{
				ExternalID: "order-1", Receiver: PaymentReceiver{Type: PaymentReceiverPhone, Phone: "0500000000"},
				Amount: money.New(100, currency.UAH), Purpose: "test payment", CallbackURL: uri,
			})

			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			sent := make(chan any, 8) // the server sends on its own goroutine
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				sent <- body[m.field]
				_, _ = w.Write([]byte(`{"paymentId":"1"}`))
			})
			for _, tc := range webhookurltest.Refused {
				err := m.call(c, tc.URL)
				require.ErrorIs(t, err, m.invalid, tc.Name)
				assert.ErrorContains(t, err, tc.Rule, tc.Name)
				assert.NotContains(t, err.Error(), webhookurltest.Secret, tc.Name)
			}
			assert.Empty(t, sent)

			for _, tc := range slices.Concat(webhookurltest.Allowed, webhookurltest.AllowedNonASCII) {
				require.NoError(t, m.call(c, tc.URL), tc.Name)
				require.Len(t, sent, 1, tc.Name)
				assert.Equal(t, tc.URL, <-sent, tc.Name)
			}
		})
	}
}
