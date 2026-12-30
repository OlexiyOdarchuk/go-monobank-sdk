package acquiring

import (
	"context"
	"fmt"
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
		"Receipt":       func(c *Client) error { return errOf(c.Receipt(ctx, invoiceID, email)) },
		"Wallet":        func(c *Client) error { return errOf(c.Wallet(ctx, walletID)) },
		"InvoiceStatus": func(c *Client) error { return errOf(c.InvoiceStatus(ctx, invoiceID)) },
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv.Close()
	clients := map[string]*Client{
		"status":    New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client())),
		"transport": New("tok", monobank.WithBaseURL("http://127.0.0.1:1"), monobank.WithRetry(1, time.Millisecond, time.Millisecond)),
		"round tripper": New("tok", monobank.WithBaseURL("http://127.0.0.1:1"), monobank.WithRetry(3, time.Millisecond, time.Millisecond),
			monobank.WithRoundTripper(rtFunc(func(r *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("%s %s giving up after 3 attempt(s)", r.Method, r.URL)
			}))),
		"doer": New("tok", monobank.WithBaseURL("http://127.0.0.1:1"), monobank.WithRetry(3, time.Millisecond, time.Millisecond),
			monobank.WithHTTPDoer(doerFn(func(r *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("proxy refused: %s", r.URL)
			}))),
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

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type doerFn func(*http.Request) (*http.Response, error)

func (f doerFn) Do(r *http.Request) (*http.Response, error) { return f(r) }
