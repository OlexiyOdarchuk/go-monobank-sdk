package laravelmonobank_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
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
		"a refusal in a 200":         `{"errCode":"X","errText":"y"}`,
		"empty":                      "",
		"null":                       "null",
		"without the client id":      `{}`,
		"a page":                     "<html>",
		"cut short":                  `{"clientId":"a"`,
		"more than one value":        `{"clientId":"a"} {}`,
		"a field of another type":    `{"clientId":5}`,
		"a list":                     `[]`,
		"a type that decodes itself": `{"clientId":"a","accounts":[{"id":"b","currencyCode":"x"}]}`,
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
