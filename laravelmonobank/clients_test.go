package laravelmonobank_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	bankapi "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func TestNothingSetGivesNoClients(t *testing.T) {
	m := laravelmonobank.From(newApp(t, nil).Context())

	_, err := m.Personal()
	if !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Errorf("Personal: got %v, want ErrNotConfigured", err)
	}
	assertContains(t, err.Error(), "MONOBANK_PERSONAL_TOKEN is not set")
	if _, err := m.Acquiring(); !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Errorf("Acquiring: got %v, want ErrNotConfigured", err)
	}
	if _, err := m.Business(); !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Errorf("Business: got %v, want ErrNotConfigured", err)
	}
	if _, err := m.Installment(); !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Errorf("Installment: got %v, want ErrNotConfigured", err)
	}
}

func TestThePersonalTokenNeverMakesAnotherClient(t *testing.T) {
	m := laravelmonobank.From(newApp(t, map[string]string{"MONOBANK_PERSONAL_TOKEN": "personal-token"}).Context())

	if _, err := m.Personal(); err != nil {
		t.Errorf("Personal: %v", err)
	}
	if _, err := m.Acquiring(); !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Errorf("Acquiring: got %v, want ErrNotConfigured", err)
	}
	if _, err := m.Business(); !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Errorf("Business: got %v, want ErrNotConfigured", err)
	}
}

func TestEachAPIGetsItsClientFromItsOwnVariables(t *testing.T) {
	m := laravelmonobank.From(newApp(t, map[string]string{
		"MONOBANK_ACQUIRING_TOKEN":      "merchant-token",
		"MONOBANK_BUSINESS_TOKEN":       "business-token",
		"MONOBANK_INSTALLMENT_STORE_ID": "store",
		"MONOBANK_INSTALLMENT_SECRET":   "installment-secret",
	}).Context())

	client, err := m.Acquiring()
	if err != nil {
		t.Fatalf("Acquiring: %v", err)
	}
	if client.Mode() != acquiring.ModeProduction {
		t.Errorf("Mode: got %q, want %q", client.Mode(), acquiring.ModeProduction)
	}
	if _, err := m.Business(); err != nil {
		t.Errorf("Business: %v", err)
	}
	if _, err := m.Installment(); err != nil {
		t.Errorf("Installment: %v", err)
	}
	if _, err := m.Personal(); !errors.Is(err, laravelmonobank.ErrNotConfigured) {
		t.Errorf("Personal: got %v, want ErrNotConfigured", err)
	}
}

func TestTheAcquiringTestTokenGivesATestClient(t *testing.T) {
	m := laravelmonobank.From(newApp(t, map[string]string{"MONOBANK_ACQUIRING_TEST_TOKEN": "test-token"}, func(cfg *laravelmonobank.Config) {
		// The application cannot declare the test token a production one.
		cfg.ClientOptions = append(cfg.ClientOptions, acquiring.WithMode(acquiring.ModeProduction))
	}).Context())

	client, err := m.Acquiring()
	if err != nil {
		t.Fatalf("Acquiring: %v", err)
	}
	if client.Mode() != acquiring.ModeTest {
		t.Errorf("Mode: got %q, want %q", client.Mode(), acquiring.ModeTest)
	}
}

func TestTheApplicationSetsACredentialInCode(t *testing.T) {
	m := laravelmonobank.From(newApp(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.PersonalToken = "from-code"
	}).Context())

	if _, err := m.Personal(); err != nil {
		t.Errorf("Personal: %v", err)
	}
}

func TestPrintingMasksTheSecrets(t *testing.T) {
	cfg := laravelmonobank.Config{
		PersonalToken:              "personal-secret",
		AcquiringToken:             "acquiring-secret",
		AcquiringTestToken:         "test-secret",
		BusinessToken:              "business-secret",
		InstallmentStoreID:         "store",
		InstallmentSecret:          "installment-secret",
		PersonalWebhookPathSecret:  webhookSecret,
		AcquiringWebhookPathSecret: "acquiring-path-secret-0123456789abcdef",
	}
	var logged strings.Builder
	slog.New(slog.NewTextHandler(&logged, nil)).Info("config", "cfg", cfg)
	for _, shown := range []string{fmt.Sprint(cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg), logged.String()} {
		for _, secret := range []string{"personal-secret", "acquiring-secret", "test-secret", "business-secret", "installment-secret", webhookSecret, "acquiring-path-secret"} {
			assertNotContains(t, shown, secret)
		}
		assertContains(t, shown, "***")
	}

	m := laravelmonobank.From(newApp(t, map[string]string{"MONOBANK_PERSONAL_TOKEN": "personal-secret"}).Context())
	assertNotContains(t, fmt.Sprintf("%+v", m), "personal-secret")
}

// bankRoute is a route that calls the bank and fails with its error.
func bankRoute(route *routing.Router, _ *config.Config) {
	route.Get("/balance", func(r *web.Request) *web.Response {
		client, err := laravelmonobank.From(r).Personal()
		if err != nil {
			return web.Fail(err)
		}
		if _, err := client.ClientInfo(r); err != nil {
			return web.Fail(err)
		}

		return web.Text("ok")
	})
}

// failingBank answers client-info with a status the client does not retry.
func failingBank(t *testing.T) func(cfg *laravelmonobank.Config) {
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/personal/client-info", monobanktest.Error(http.StatusForbidden, "forbidden"))

	return func(cfg *laravelmonobank.Config) {
		cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
	}
}

func TestABankErrorAnswers502(t *testing.T) {
	client := newAppWith(t, laravel.Options{Routes: laravel.Routes{Web: bankRoute}},
		map[string]string{"MONOBANK_PERSONAL_TOKEN": "personal-token"}, failingBank(t))

	client.Get("/balance").AssertStatus(http.StatusBadGateway)
	client.GetJSON("/balance").AssertStatus(http.StatusBadGateway)
}

// An answer that the SDK could not use is the bank's failure, whatever is wrong
// with it, and not the application's.
func TestAnUnusableAnswerAnswers502(t *testing.T) {
	for name, body := range map[string]string{
		"a refusal in a 200":             `{"errCode":"X","errText":"y"}`,
		"empty":                          "",
		"null":                           "null",
		"without the client id":          `{}`,
		"a page":                         "<html>",
		"cut short":                      `{"clientId":"a"`,
		"more than one value":            `{"clientId":"a"} {}`,
		"a field of another type":        `{"clientId":5}`,
		"a list":                         `[]`,
		"an account without a usable id": `{"clientId":"a","accounts":[{"id":["b"]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := monobanktest.NewServer(t)
			srv.Handle(http.MethodGet, "/personal/client-info", monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, body)
			}))
			client := newAppWith(t, laravel.Options{Routes: laravel.Routes{Web: bankRoute}},
				map[string]string{"MONOBANK_PERSONAL_TOKEN": "personal-token"}, func(cfg *laravelmonobank.Config) {
					cfg.ClientOptions = append(cfg.ClientOptions, srv.Option())
				})

			client.Get("/balance").AssertStatus(http.StatusBadGateway)
		})
	}
}

// The same for the clients and calls that read an answer in another way.
func TestUnusableAnswersOfOtherCallsAnswer502(t *testing.T) {
	const second = 1700000000
	from, to := time.Unix(second-10, 0), time.Unix(second, 0)
	// page is a full page of a statement, all of it at one second.
	page := func(rows int, at int64) string {
		var all []string
		for i := range rows {
			all = append(all, fmt.Sprintf(`{"id":"%d","time":%d,"amount":1,"currencyCode":980}`, i, at))
		}

		return "[" + strings.Join(all, ",") + "]"
	}
	statement := func(r *web.Request, m *laravelmonobank.Monobank) error {
		client, err := m.Personal()
		if err == nil {
			_, err = client.TransactionsRange(r, "account", from, to)
		}

		return err
	}
	paymentStatus := func(r *web.Request, m *laravelmonobank.Monobank) error {
		client, err := m.Personal()
		if err == nil {
			_, err = client.PaymentStatus(r, "a")
		}

		return err
	}
	for name, tc := range map[string]struct {
		body string
		cut  bool
		call func(r *web.Request, m *laravelmonobank.Monobank) error
	}{
		"personal, the end of the range is ignored": {body: page(500, second+100), call: statement},
		"personal, too many rows in one second":     {body: page(500, second-5), call: statement},
		"personal, cut short":                       {body: page(2, second)[:60], cut: true, call: statement},
		"personal, a row with an unreadable amount": {body: `[{"id":"a","time":1700000000,"amount":"x"}]`, call: statement},
		"personal, another payment":                 {body: `{"paymentId":"b","status":"success"}`, call: paymentStatus},
		"personal, a repeated field":                {body: `{"paymentId":"a","status":"success","Status":"failure"}`, call: paymentStatus},
		"business, too many rows in one second": {
			body: strings.ReplaceAll(page(business.StatementMaxLimit, second-10), "980", `"980"`),
			call: func(r *web.Request, m *laravelmonobank.Monobank) error {
				client, err := m.Business()
				if err != nil {
					return err
				}
				for _, err = range client.StatementAll(r, "UA293220010000026000000000001", from, to, 100) {
					if err != nil {
						return err
					}
				}

				return nil
			},
		},
		"business, cut short": {body: `[{"iban":"a"`, cut: true, call: func(r *web.Request, m *laravelmonobank.Monobank) error {
			client, err := m.Business()
			if err == nil {
				_, err = client.Accounts(r)
			}

			return err
		}},
		"acquiring, cut short": {body: `{"key":"a"`, cut: true, call: func(r *web.Request, m *laravelmonobank.Monobank) error {
			client, err := m.Acquiring()
			if err == nil {
				_, err = client.PubKey(r)
			}

			return err
		}},
		"installment, cut short": {body: `{"order_id":"a"`, cut: true, call: func(r *web.Request, m *laravelmonobank.Monobank) error {
			client, err := m.Installment()
			if err == nil {
				_, err = client.OrderState(r, "a")
			}

			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.cut { // more is promised than comes
					w.Header().Set("Content-Length", strconv.Itoa(len(tc.body)+10))
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			failed := errors.New("the call did not fail")
			client := newAppWith(t, laravel.Options{Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
				route.Get("/call", func(r *web.Request) *web.Response {
					if err := tc.call(r, laravelmonobank.From(r)); err != nil {
						failed = err
					}

					return web.Fail(failed)
				})
			}}}, map[string]string{
				"MONOBANK_PERSONAL_TOKEN": "a", "MONOBANK_ACQUIRING_TOKEN": "b", "MONOBANK_BUSINESS_TOKEN": "c",
				"MONOBANK_INSTALLMENT_STORE_ID": "d", "MONOBANK_INSTALLMENT_SECRET": "e",
			}, func(cfg *laravelmonobank.Config) {
				cfg.ClientOptions = append(cfg.ClientOptions,
					monobank.WithBaseURL(srv.URL), monobank.WithInsecureBaseURL(true), monobank.WithRetry(1, 0, 0))
				cfg.InstallmentOptions = append(cfg.InstallmentOptions,
					installment.WithBaseURL(srv.URL), installment.WithInsecureBaseURL(true), installment.WithRetry(1, 0, 0))
			})

			if got := client.Get("/call").Status; got != http.StatusBadGateway {
				t.Errorf("%d for %v", got, failed)
			}
		})
	}
}

// The errors that say so, one by one, and those that say something else.
func TestErrorsOfAnUnusableAnswer(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{fmt.Errorf("a: %w", monobank.ErrEmptyResponse), http.StatusBadGateway},
		{fmt.Errorf("a: %w", monobank.ErrResponseTooLarge), http.StatusBadGateway},
		{fmt.Errorf("a: %w", installment.ErrIncompleteResponse), http.StatusBadGateway},
		{fmt.Errorf("a: %w", installment.ErrResponseTooLarge), http.StatusBadGateway},
		{fmt.Errorf("a: %w", business.ErrStatementOrder), http.StatusBadGateway},
		{fmt.Errorf("a: %w", business.ErrStatementOverflow), http.StatusBadGateway},
		{fmt.Errorf("a: %w", bankapi.ErrStatementOverflow), http.StatusBadGateway},
		{&json.SyntaxError{}, http.StatusInternalServerError}, // of the application's own JSON
		{io.ErrUnexpectedEOF, http.StatusInternalServerError},
	} {
		client := newAppWith(t, laravel.Options{Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Get("/fail", func(*web.Request) *web.Response { return web.Fail(tc.err) })
		}}}, nil)

		if got := client.Get("/fail").Status; got != tc.want {
			t.Errorf("%v: %d, want %d", tc.err, got, tc.want)
		}
	}
}

func TestAMissingClientIsNotABankError(t *testing.T) {
	client := newAppWith(t, laravel.Options{Routes: laravel.Routes{Web: bankRoute}}, nil)

	client.Get("/balance").AssertStatus(http.StatusInternalServerError)
}

func TestTheApplicationSetsItsOwnStatusForBankErrors(t *testing.T) {
	options := laravel.Options{
		Routes: laravel.Routes{Web: bankRoute},
		Errors: web.Errors{Respond: func(_ *web.Request, res *web.Response, _ error) *web.Response {
			return res.WithStatus(http.StatusServiceUnavailable)
		}},
	}
	client := newAppWith(t, options, map[string]string{"MONOBANK_PERSONAL_TOKEN": "personal-token"}, failingBank(t))

	client.Get("/balance").AssertStatus(http.StatusServiceUnavailable)
}
