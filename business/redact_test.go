package business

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

// Errors from calls that put a value in the URL do not contain that
// value, whether the API answers with an error status or the request
// fails in transport.
func TestErrors_doNotContainRequestValues(t *testing.T) {
	const (
		iban    = "UA213223130000026007233566001"
		taxID   = "3096889974"
		query   = "Шевченко Тарас 4111111111111111"
		extRef  = "ext-ref-MARK-5"
		payID   = "pay-MARK-6"
		regID   = "reg-MARK-7"
		contact = "contact-MARK-8"
	)
	from, to := time.Unix(1700000000, 0), time.Unix(1700086400, 0)
	values := []string{iban, taxID, query, url.QueryEscape(query), "4111111111111111", extRef,
		payID, regID, contact, "1700000000", "1700086400", "2026-01"}

	ctx := context.Background()
	calls := map[string]func(c *Client) error{
		"Account": func(c *Client) error { _, err := c.Account(ctx, iban); return err },
		"AccountBalances": func(c *Client) error {
			_, err := c.AccountBalances(ctx, iban, "2026-01-01", "2026-01-31")
			return err
		},
		"Statement":    func(c *Client) error { _, err := c.Statement(ctx, iban, from, to, "", 0); return err },
		"PayslipPDF":   func(c *Client) error { _, err := c.PayslipPDF(ctx, taxID, "2026-01"); return err },
		"ImportStatus": func(c *Client) error { _, err := c.ImportStatus(ctx, "2026-01"); return err },
		"SearchContacts": func(c *Client) error {
			_, err := c.SearchContacts(ctx, query, 10, 0)
			return err
		},
		"ContactByID":  func(c *Client) error { _, err := c.ContactByID(ctx, contact); return err },
		"PaymentState": func(c *Client) error { _, err := c.PaymentState(ctx, payID); return err },
		"PaymentStateByReference": func(c *Client) error {
			_, err := c.PaymentStateByReference(ctx, extRef)
			return err
		},
		"SalaryRegistryStatus": func(c *Client) error {
			_, err := c.SalaryRegistryStatus(ctx, regID)
			return err
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorDescription":"not found"}`))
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
