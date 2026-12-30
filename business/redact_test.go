package business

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
		regID   = "f00dcafe-4b1d-4bad-8bad-0123456789ab"
		contact = "d00dfeed-4b1d-4bad-8bad-0123456789ab"
	)
	from, to := time.Unix(1700000000, 0), time.Unix(1700086400, 0)
	values := []string{iban, taxID, query, url.QueryEscape(query), "4111111111111111", extRef,
		payID, regID, contact, "1700000000", "1700086400", "2026-01"}

	ctx := context.Background()
	calls := map[string]func(c *Client) error{
		"Account": func(c *Client) error { return errOf(c.Account(ctx, iban)) },
		"AccountBalances": func(c *Client) error {
			return errOf(c.AccountBalances(ctx, iban, "2026-01-01", "2026-01-31"))
		},
		"Statement":    func(c *Client) error { return errOf(c.Statement(ctx, iban, from, to, "", 0)) },
		"PayslipPDF":   func(c *Client) error { return errOf(c.PayslipPDF(ctx, taxID, "2026-01")) },
		"ImportStatus": func(c *Client) error { return errOf(c.ImportStatus(ctx, "2026-01")) },
		"SearchContacts": func(c *Client) error {
			return errOf(c.SearchContacts(ctx, query, 10, 0))
		},
		"ContactByID":  func(c *Client) error { return errOf(c.ContactByID(ctx, contact)) },
		"PaymentState": func(c *Client) error { return errOf(c.PaymentState(ctx, payID)) },
		"PaymentStateByReference": func(c *Client) error {
			return errOf(c.PaymentStateByReference(ctx, extRef))
		},
		"SalaryRegistryStatus": func(c *Client) error {
			return errOf(c.SalaryRegistryStatus(ctx, regID))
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
