package openbanking

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// A payment and its authorisation are sent once, also with
// WithUnsafeRetries. The two calls of a consent, which move no money, are
// retried with that option.
func TestPaymentCallsAreSentOnce(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		call func(*Client) error
		once bool
	}{
		"CreatePayment": {once: true, call: func(c *Client) error {
			_, err := c.CreatePayment(ctx, CreditTransfers, validPayment(), testConsentOptions())

			return err
		}},
		"StartPaymentAuthorisation": {once: true, call: func(c *Client) error {
			_, err := c.StartPaymentAuthorisation(ctx, CreditTransfers, "p1", AuthorisationOptions{})

			return err
		}},
		"CreateConsent": {call: func(c *Client) error {
			_, err := c.CreateConsent(ctx, validConsent(), testConsentOptions())

			return err
		}},
		"StartConsentAuthorisation": {call: func(c *Client) error {
			_, err := c.StartConsentAuthorisation(ctx, "c1")

			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if n.Add(1) == 1 {
					w.WriteHeader(http.StatusBadGateway)

					return
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			cli := New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(true))
			defer func() { _ = cli.Close() }()

			err := tc.call(cli)
			if !tc.once {
				require.NoError(t, err)
				assert.Equal(t, int32(2), n.Load())

				return
			}
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}
