package acquiring

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// Errors from calls that put a value in the query do not contain that
// value, whether the API answers with an error status or the request
// fails in transport.
func TestErrors_doNotContainRequestValues(t *testing.T) {
	const (
		cardToken = "card-MARK-TOKEN-1"
		email     = "buyer@example.com"
		walletID  = "wallet-MARK-2"
		invoiceID = "inv-MARK-3"
	)
	values := []string{cardToken, email, url.QueryEscape(email), walletID, invoiceID}

	ctx := context.Background()
	calls := map[string]func(c *Client) error{
		"DeleteCard":    func(c *Client) error { return c.DeleteCard(ctx, cardToken) },
		"Receipt":       func(c *Client) error { _, err := c.Receipt(ctx, invoiceID, email); return err },
		"Wallet":        func(c *Client) error { _, err := c.Wallet(ctx, walletID); return err },
		"InvoiceStatus": func(c *Client) error { _, err := c.InvoiceStatus(ctx, invoiceID); return err },
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv.Close()
	clients := map[string]*Client{
		"status":    New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client())),
		"transport": New("tok", monobank.WithBaseURL("http://127.0.0.1:1"), monobank.WithRetry(1, time.Millisecond, time.Millisecond)),
	}

	for cname, c := range clients {
		for name, call := range calls {
			t.Run(cname+"/"+name, func(t *testing.T) {
				err := call(c)
				require.Error(t, err)
				for _, v := range values {
					assert.NotContains(t, err.Error(), v)
				}
			})
		}
	}
}
