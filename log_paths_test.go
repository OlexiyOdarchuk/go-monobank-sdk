package monobank_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// Values of a request that must not reach a log at any level.
const (
	logAccount = "acc-MARK-1"
	logIBAN    = "UA213223130000026007233566001"
	logUUID    = "f00dcafe-4b1d-4bad-8bad-0123456789ab"
	logQuery   = "query-MARK-7"
	logWord    = "lowercaseid" // reads like a part of a route
)

func fails[T any](_ T, err error) error { return err }

// Every method that puts a value in the path, and some that put one in the
// query, logs its route only: after an answer, an API error and a failure of
// the network.
func TestWithLogger_pathsHaveNoValues(t *testing.T) {
	from, to := time.Unix(1700000001, 0), time.Unix(1700086401, 0)
	ctx := context.Background()
	const prod = openbanking.CreditTransfers
	ao := openbanking.AccountOptions{ConsentID: logAccount}
	pers := func(f func(*personal.Client) error) func(...monobank.Option) error {
		return func(o ...monobank.Option) error { return f(personal.New("tok", o...)) }
	}
	corp := func(f func(*corporate.Client) error) func(...monobank.Option) error {
		return func(o ...monobank.Option) error {
			c, err := corporate.New(publicMaker{}, o...)
			if err != nil {
				return err
			}

			return f(c)
		}
	}
	biz := func(f func(*business.Client) error) func(...monobank.Option) error {
		return func(o ...monobank.Option) error { return f(business.New("tok", o...)) }
	}
	ob := func(f func(*openbanking.Client) error) func(...monobank.Option) error {
		return func(o ...monobank.Option) error { return f(openbanking.New(o...)) }
	}
	acq := func(f func(*acquiring.Client) error) func(...monobank.Option) error {
		return func(o ...monobank.Option) error { return f(acquiring.New("tok", o...)) }
	}
	for _, tc := range []struct {
		route string
		call  func(...monobank.Option) error
	}{
		{"/personal/statement/{account}/{from}/{to}", pers(func(c *personal.Client) error { return fails(c.Transactions(ctx, logAccount, from, to)) })},
		{"/personal/statement/{account}/{from}/{to}", corp(func(c *corporate.Client) error {
			return fails(c.Transactions(ctx, "req", logAccount, from, to))
		})},
		{"/ext/v1/statement/{account}/{from}/{to}", biz(func(c *business.Client) error { return fails(c.Statement(ctx, logIBAN, from, to, "", 0)) })},
		{"/ext/v1/accounts/{iban}", biz(func(c *business.Client) error { return fails(c.Account(ctx, logIBAN)) })},
		{"/ext/v1/accounts/{iban}/balances", biz(func(c *business.Client) error {
			return fails(c.AccountBalances(ctx, logIBAN, "2026-01-01", "2026-01-02"))
		})},
		{"/ext/v1/payment/{id}/state", biz(func(c *business.Client) error { return fails(c.PaymentState(ctx, logUUID)) })},
		{"/ext/v1/payments/salary/registries/{id}/status", biz(func(c *business.Client) error { return fails(c.SalaryRegistryStatus(ctx, logUUID)) })},
		{"/ext/v1/salary-contacts/{id}", biz(func(c *business.Client) error { return fails(c.ContactByID(ctx, logUUID)) })},
		{"/ext/v1/salary-contacts/{id}", biz(func(c *business.Client) error { return c.DeleteContact(ctx, logUUID) })},
		{"/ext/v1/salary-contacts/search", biz(func(c *business.Client) error { return fails(c.SearchContacts(ctx, logQuery, 1, 0)) })},
		{"/ext/v2/accounts/{account}/balances", ob(func(c *openbanking.Client) error { return fails(c.Balances(ctx, logAccount, ao)) })},
		{"/ext/v2/accounts/{account}/transactions", ob(func(c *openbanking.Client) error {
			return fails(c.Transactions(ctx, logAccount, openbanking.TransactionsOptions{AccountOptions: ao, BookingStatus: "booked"}))
		})},
		{"/ext/v2/consents/account-access/{consent}", ob(func(c *openbanking.Client) error { return fails(c.Consent(ctx, logAccount)) })},
		{"/ext/v2/consents/account-access/{consent}", ob(func(c *openbanking.Client) error { return c.RevokeConsent(ctx, logAccount) })},
		{"/ext/v2/consents/account-access/{consent}/status", ob(func(c *openbanking.Client) error { return fails(c.ConsentStatus(ctx, logAccount)) })},
		{"/ext/v2/consents/account-access/{consent}/authorisations", ob(func(c *openbanking.Client) error { return fails(c.StartConsentAuthorisation(ctx, logAccount)) })},
		{"/ext/v2/payments/{product}/{payment}", ob(func(c *openbanking.Client) error { return fails(c.Payment(ctx, prod, logAccount)) })},
		{"/ext/v2/payments/{product}/{payment}", ob(func(c *openbanking.Client) error { return c.CancelPayment(ctx, prod, logAccount) })},
		{"/ext/v2/payments/{product}/{payment}/status", ob(func(c *openbanking.Client) error { return fails(c.PaymentStatus(ctx, prod, logAccount)) })},
		{"/ext/v2/payments/{product}/{payment}/authorisations", ob(func(c *openbanking.Client) error { return fails(c.PaymentAuthorisations(ctx, prod, logAccount)) })},
		{"/ext/v2/payments/{product}/{payment}/authorisations/{authorisation}", ob(func(c *openbanking.Client) error {
			return fails(c.PaymentAuthorisationStatus(ctx, prod, logAccount, logQuery))
		})},
		{"/api/merchant/invoice/status", acq(func(c *acquiring.Client) error { return fails(c.InvoiceStatus(ctx, logQuery)) })},
		{"/personal/statement/{account}/{from}/{to}", pers(func(c *personal.Client) error { return fails(c.Transactions(ctx, logWord, from, to)) })},
	} {
		for outcome, status := range map[string]int{"answer": http.StatusOK, "API error": http.StatusBadRequest, "no answer": 0} {
			t.Run(tc.route+" "+outcome, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					if status == 0 {
						panic(http.ErrAbortHandler)
					}
					w.WriteHeader(status)
				}))
				defer srv.Close()
				var out bytes.Buffer
				logger := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))

				// The base URL of a reverse proxy has a path of its own.
				_ = tc.call(monobank.WithBaseURL(srv.URL+"/mono/v2"), monobank.WithHTTPClient(srv.Client()),
					monobank.WithLogger(logger), monobank.WithRetry(1, 0, 0))

				lines := strings.Split(strings.TrimSpace(out.String()), "\n")
				require.Len(t, lines, 2)
				assert.Contains(t, lines[0], "monobank: sending request")
				for _, line := range lines {
					assert.Contains(t, line, "/mono/v2"+tc.route)
					for _, value := range []string{"MARK", logWord, logIBAN, logUUID, "1700000001", "1700086401"} {
						assert.NotContains(t, line, value)
					}
				}
			})
		}
	}
}

// An answer that cannot be read is an error that names the field, in every
// package, and never shows the value.
func TestDecodeError_namesTheFieldNotTheValue(t *testing.T) {
	const value = "UA48150000999"
	ctx := context.Background()
	for name, tc := range map[string]struct {
		body, want string
		call       func(...monobank.Option) error
	}{
		"personal": {`{"clientId":["` + value + `"],"name":7}`, `field "clientId"`, func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).ClientInfo(ctx))
		}},
		"a type that decodes itself": {`{"clientId":"c","accounts":[{"id":["` + value + `"]}]}`, `field "accounts[0].id"`, func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).ClientInfo(ctx))
		}},
		"payment": {`["` + value + `"]`, "not a JSON object", func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).PaymentStatus(ctx, "p"))
		}},
		"new payment": {`["` + value + `"]`, "not a JSON object", func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).CreatePayment(ctx, personal.PaymentCreateRequest{
				ExternalID: "order", Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: "0500000000"},
				Amount: money.New(15000, currency.UAH), Purpose: "purpose", CallbackURL: "https://example.test/callback",
			}))
		}},
		"canceled payment": {`["` + value + `"]`, "not a JSON object", func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).CancelPayment(ctx, "p"))
		}},
		"payslips": {`{"result":{"totalEmployees":["` + value + `"]}}`, `field "result.totalEmployees"`, func(o ...monobank.Option) error {
			return fails(business.New("tok", o...).ImportStatus(ctx, "2026-01"))
		}},
		"payslips, not JSON": {`Ж` + value, "not JSON", func(o ...monobank.Option) error {
			return fails(business.New("tok", o...).ImportStatus(ctx, "2026-01"))
		}},
		"bank, not JSON": {`Ж` + value, "not JSON", func(o ...monobank.Option) error { return fails(bank.New(o...).Rates(ctx)) }},
		"openbanking, not JSON": {`Ж` + value, "not JSON", func(o ...monobank.Option) error {
			return fails(openbanking.New(o...).ConsentStatus(ctx, "c"))
		}},
		"openbanking, not an object": {`["` + value + `"]`, "not a JSON object", func(o ...monobank.Option) error {
			return fails(openbanking.New(o...).ConsentStatus(ctx, "c"))
		}},
		"acquiring, not JSON": {`Ж` + value, "not JSON", func(o ...monobank.Option) error {
			return fails(acquiring.New("tok", o...).InvoiceStatus(ctx, "a"))
		}},
		"acquiring, not an object": {`["` + value + `"]`, "not a JSON object", func(o ...monobank.Option) error {
			return fails(acquiring.New("tok", o...).InvoiceStatus(ctx, "a"))
		}},
		"acquiring, a list": {`{"list":[{"qrId":["` + value + `"]}]}`, `list[0]: field "qrId"`, func(o ...monobank.Option) error {
			return fails(acquiring.New("tok", o...).QRList(ctx))
		}},
		"acquiring": {`{"invoiceId":"a","status":"success","amount":"` + value + `"}`, "amount that cannot be read", func(o ...monobank.Option) error {
			return fails(acquiring.New("tok", o...).InvoiceStatus(ctx, "a"))
		}},
		"business": {`{"id":["` + value + `"]}`, `field "id"`, func(o ...monobank.Option) error {
			return fails(business.New("tok", o...).ContactByID(ctx, logUUID))
		}},
		"openbanking": {`{"consentStatus":["` + value + `"]}`, "consentStatus", func(o ...monobank.Option) error {
			return fails(openbanking.New(o...).ConsentStatus(ctx, "c"))
		}},
		"corporate": {`{"prolongStatus":["` + value + `"]}`, `prolongStatus`, func(o ...monobank.Option) error {
			c, err := corporate.New(publicMaker{}, o...)
			if err != nil {
				return err
			}

			return fails(c.CheckAuthStatus(ctx, "r"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(tc.body)) }))
			defer srv.Close()

			err := tc.call(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.NotRegexp(t, "json:|invalid character|Go value", err.Error())
			for level := err; level != nil; level = errors.Unwrap(level) {
				assert.NotContains(t, level.Error(), value)
			}
		})
	}
}
