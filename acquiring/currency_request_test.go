package acquiring_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// Every request with a currency code is checked before it is sent: 1 to 999,
// and 0 only where the bank has a default.
func TestRequestCurrency_range(t *testing.T) {
	for name, tc := range map[string]struct {
		optional bool
		call     func(*acquiring.Client, currency.Code) error
	}{
		"CreateInvoiceRequest": {true, func(c *acquiring.Client, ccy currency.Code) error {
			return errOf(c.CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: 100, Currency: ccy}))
		}},
		"SubscriptionCreateRequest": {true, func(c *acquiring.Client, ccy currency.Code) error {
			return errOf(c.SubscriptionCreate(t.Context(), &acquiring.SubscriptionCreateRequest{Amount: 100, Interval: "1m", Currency: ccy}))
		}},
		"PaymentDirectRequest": {true, func(c *acquiring.Client, ccy currency.Code) error {
			return errOf(c.PaymentDirect(t.Context(), &acquiring.PaymentDirectRequest{Amount: 100, Currency: ccy, CardData: docsCard()}))
		}},
		"WalletPaymentRequest": {false, func(c *acquiring.Client, ccy currency.Code) error {
			return errOf(c.WalletPayment(t.Context(), &acquiring.WalletPaymentRequest{
				Amount: 100, Currency: ccy, CardToken: "tok", InitiationKind: acquiring.InitClient,
			}))
		}},
		"SyncPaymentRequest": {false, func(c *acquiring.Client, ccy currency.Code) error {
			return errOf(c.SyncPayment(t.Context(), &acquiring.SyncPaymentRequest{
				Amount: 100, Currency: ccy, ApplePay: applePay(),
			}))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, ccy := range []currency.Code{-980, -1, 0, 1000, 65536, 1, 980, 999} {
				sent := 0
				cli := acquiring.New("tok", monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
					sent++

					return &http.Response{StatusCode: 400, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				})))
				err := tc.call(cli, ccy)
				if ccy >= 1 && ccy <= 999 || ccy == 0 && tc.optional {
					require.NotErrorIs(t, err, acquiring.ErrInvalidRequest, ccy)
					assert.Equal(t, 1, sent, ccy)

					continue
				}
				require.ErrorIs(t, err, acquiring.ErrInvalidRequest, ccy)
				assert.Contains(t, err.Error(), name+".Currency")
				assert.Zero(t, sent, ccy)
			}
		})
	}
}
