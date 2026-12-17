package laravelmonobank_test

import (
	"context"
	"log/slog"
	"maps"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
)

func onPersonal(context.Context, *webhook.Response) error { return nil }

func onAcquiring(context.Context, *acquiring.InvoiceStatusResponse) error { return nil }

func TestNothingSetStarts(t *testing.T) {
	starts(t, nil)
}

// Laravel reads a quoted value without trimming it, so "  " is set.
func TestABlankVariableStopsTheStart(t *testing.T) {
	for _, name := range variables {
		t.Run(name, func(t *testing.T) {
			got := startError(t, map[string]string{name: `"   "`})
			assertContains(t, got, name+" is set but blank")
		})
	}
}

// What Laravel reads as unset is unset here too: no client, no error.
func TestAnEmptyOrNullVariableIsUnset(t *testing.T) {
	for _, value := range []string{"", "null", "(empty)"} {
		starts(t, map[string]string{"MONOBANK_PERSONAL_TOKEN": value})
	}
}

func TestHalfOfTheInstallmentPairStopsTheStart(t *testing.T) {
	got := startError(t, map[string]string{"MONOBANK_INSTALLMENT_STORE_ID": "store"})
	assertContains(t, got, "MONOBANK_INSTALLMENT_SECRET is not set")

	got = startError(t, map[string]string{"MONOBANK_INSTALLMENT_SECRET": "secret-value"})
	assertContains(t, got, "MONOBANK_INSTALLMENT_STORE_ID is not set")
	assertNotContains(t, got, "secret-value")
}

func TestBothAcquiringTokensStopTheStart(t *testing.T) {
	got := startError(t, map[string]string{
		"MONOBANK_ACQUIRING_TOKEN":      "merchant-token",
		"MONOBANK_ACQUIRING_TEST_TOKEN": "test-token",
	})
	assertContains(t, got, "MONOBANK_ACQUIRING_TOKEN and MONOBANK_ACQUIRING_TEST_TOKEN are both set")
	assertNotContains(t, got, "merchant-token")
	assertNotContains(t, got, "test-token")
}

func TestThePersonalTokenInTheAcquiringSlotStopsTheStart(t *testing.T) {
	got := startError(t, map[string]string{
		"MONOBANK_PERSONAL_TOKEN":  "the-same-token",
		"MONOBANK_ACQUIRING_TOKEN": "the-same-token",
	})
	assertContains(t, got, "MONOBANK_ACQUIRING_TOKEN equals MONOBANK_PERSONAL_TOKEN")
	assertNotContains(t, got, "the-same-token")

	// The test token is the personal token: that is its own variable.
	starts(t, map[string]string{
		"MONOBANK_PERSONAL_TOKEN":       "the-same-token",
		"MONOBANK_ACQUIRING_TEST_TOKEN": "the-same-token",
	})
	starts(t, map[string]string{
		"MONOBANK_PERSONAL_TOKEN":  "personal-token",
		"MONOBANK_ACQUIRING_TOKEN": "merchant-token",
	})
}

// The check runs after the configure functions, on what they set too.
func TestTheChecksSeeValuesSetInCode(t *testing.T) {
	got := startError(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.PersonalToken = "the-same-token"
		cfg.AcquiringToken = "the-same-token"
	})
	assertContains(t, got, "MONOBANK_ACQUIRING_TOKEN equals MONOBANK_PERSONAL_TOKEN")
}

// webhookSecrets are the path secret variables, each with the
// configuration that mounts its route.
var webhookSecrets = []struct {
	variable string
	vars     map[string]string
	mount    func(cfg *laravelmonobank.Config)
}{
	{"MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET", nil, func(cfg *laravelmonobank.Config) { cfg.PersonalWebhook.OnEvent = onPersonal }},
	{"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET", map[string]string{"MONOBANK_ACQUIRING_TOKEN": "merchant-token"},
		func(cfg *laravelmonobank.Config) { cfg.AcquiringWebhook.OnEvent = onAcquiring }},
}

func with(vars map[string]string, name, value string) map[string]string {
	all := maps.Clone(vars)
	if all == nil {
		all = map[string]string{}
	}
	all[name] = value

	return all
}

func TestAShortWebhookPathSecretStopsTheStart(t *testing.T) {
	for _, w := range webhookSecrets {
		for _, secret := range []string{"short", webhookSecret + "/x", webhookSecret + "{x}", webhookSecret + ".x"} {
			got := startError(t, with(w.vars, w.variable, secret), w.mount)
			assertContains(t, got, w.variable+" must be at least 32")
			assertNotContains(t, got, secret)
		}
	}
}

func TestAWebhookPathSecretWithoutOnEventStopsTheStart(t *testing.T) {
	for _, w := range webhookSecrets {
		got := startError(t, with(w.vars, w.variable, webhookSecret))
		assertContains(t, got, w.variable+" is set, but")
		assertContains(t, got, "OnEvent is nil")
		assertNotContains(t, got, webhookSecret)
	}
}

func TestAnOnEventWithoutItsPathSecretStopsTheStart(t *testing.T) {
	for _, w := range webhookSecrets {
		got := startError(t, w.vars, w.mount)
		assertContains(t, got, w.variable+" is not")
	}
}

func TestAMountedAcquiringRouteWithoutItsVariablesStopsTheStart(t *testing.T) {
	got := startError(t, map[string]string{"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": webhookSecret}, func(cfg *laravelmonobank.Config) {
		cfg.AcquiringWebhook.OnEvent = onAcquiring
	})
	assertContains(t, got, "neither MONOBANK_ACQUIRING_TOKEN nor MONOBANK_ACQUIRING_TEST_TOKEN is set")
}

func TestRoutesThatAreNotMountedNeedNothing(t *testing.T) {
	starts(t, map[string]string{"MONOBANK_PERSONAL_TOKEN": "personal-token"})
}

// Every API is opt-in: an acquiring-only application needs nothing of the
// personal webhook, though the personal token is set.
func TestAnAcquiringOnlyApplicationNeedsNoPersonalWebhook(t *testing.T) {
	starts(t, map[string]string{
		"MONOBANK_PERSONAL_TOKEN":                "personal-token",
		"MONOBANK_ACQUIRING_TOKEN":               "merchant-token",
		"MONOBANK_ACQUIRING_WEBHOOK_PATH_SECRET": webhookSecret,
	}, func(cfg *laravelmonobank.Config) {
		cfg.AcquiringWebhook.OnEvent = onAcquiring
	})
}

// startLog starts an application with the package in environment appEnv
// and returns what it logged while starting.
func startLog(t *testing.T, appEnv config.Environment, vars map[string]string) string {
	t.Helper()
	cfg := laraveltest.Config()
	cfg.App.Env = appEnv
	var logged strings.Builder
	app, err := laravel.New(laravel.Options{
		Config:   cfg,
		Env:      config.NewEnv(env(vars)),
		Logger:   slog.New(slog.NewTextHandler(&logged, nil)),
		Packages: []laravel.Package{laravelmonobank.New()},
	})
	if err != nil {
		t.Fatalf("the application did not start: %v", err)
	}
	_ = app.Close()

	return logged.String()
}

func TestTheAcquiringTestTokenInProductionLogsAWarning(t *testing.T) {
	got := startLog(t, config.Production, map[string]string{"MONOBANK_ACQUIRING_TEST_TOKEN": "test-token"})
	assertContains(t, got, "level=WARN")
	assertContains(t, got, "MONOBANK_ACQUIRING_TEST_TOKEN is set and APP_ENV is production")
	assertNotContains(t, got, "test-token")

	assertNotContains(t, startLog(t, config.Local, map[string]string{"MONOBANK_ACQUIRING_TEST_TOKEN": "test-token"}),
		"MONOBANK_ACQUIRING_TEST_TOKEN")
	assertNotContains(t, startLog(t, config.Production, map[string]string{"MONOBANK_ACQUIRING_TOKEN": "merchant-token"}),
		"MONOBANK_ACQUIRING_TEST_TOKEN")
}

func TestAPublishedInstallmentTestStoreInProductionLogsAWarning(t *testing.T) {
	const warning = "test credentials published in the installment spec"
	for _, store := range []map[string]string{
		{"MONOBANK_INSTALLMENT_STORE_ID": "test_store_with_confirm", "MONOBANK_INSTALLMENT_SECRET": "secret_98765432--123-123"},
		{"MONOBANK_INSTALLMENT_STORE_ID": "COMFY", "MONOBANK_INSTALLMENT_SECRET": "sign_key"},
	} {
		got := startLog(t, config.Production, store)
		assertContains(t, got, "level=WARN")
		assertContains(t, got, "MONOBANK_INSTALLMENT_STORE_ID and MONOBANK_INSTALLMENT_SECRET are "+warning)
		assertNotContains(t, got, store["MONOBANK_INSTALLMENT_SECRET"])

		assertNotContains(t, startLog(t, config.Local, store), warning)
	}
	assertNotContains(t, startLog(t, config.Production, map[string]string{
		"MONOBANK_INSTALLMENT_STORE_ID": "test_store_with_confirm",
		"MONOBANK_INSTALLMENT_SECRET":   "the-store-own-secret",
	}), warning)
	assertNotContains(t, startLog(t, config.Production, map[string]string{
		"MONOBANK_INSTALLMENT_STORE_ID": "my-store",
		"MONOBANK_INSTALLMENT_SECRET":   "sign_key",
	}), warning)
}
