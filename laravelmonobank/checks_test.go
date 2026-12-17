package laravelmonobank_test

import (
	"context"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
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

func TestAShortWebhookSecretStopsTheStart(t *testing.T) {
	for _, secret := range []string{"short", webhookSecret + "/x", webhookSecret + "{x}"} {
		got := startError(t, map[string]string{"MONOBANK_PERSONAL_WEBHOOK_SECRET": secret}, func(cfg *laravelmonobank.Config) {
			cfg.PersonalWebhook.OnEvent = onPersonal
		})
		assertContains(t, got, "MONOBANK_PERSONAL_WEBHOOK_SECRET must be at least 32")
		assertNotContains(t, got, secret)
	}
}

func TestAMountedPersonalRouteWithoutOnEventStopsTheStart(t *testing.T) {
	got := startError(t, map[string]string{"MONOBANK_PERSONAL_WEBHOOK_SECRET": webhookSecret})
	assertContains(t, got, "OnEvent is nil")
	assertNotContains(t, got, webhookSecret)

	got = startError(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.PersonalWebhookPath = "/hooks/" + webhookSecret
	})
	assertContains(t, got, "OnEvent is nil")
	assertNotContains(t, got, webhookSecret)
}

func TestAPersonalOnEventWithoutAPathStopsTheStart(t *testing.T) {
	got := startError(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.PersonalWebhook.OnEvent = onPersonal
	})
	assertContains(t, got, "MONOBANK_PERSONAL_WEBHOOK_SECRET is not")
}

func TestAMountedAcquiringRouteWithoutItsVariablesStopsTheStart(t *testing.T) {
	got := startError(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.AcquiringWebhook.OnEvent = onAcquiring
	})
	assertContains(t, got, "neither MONOBANK_ACQUIRING_TOKEN nor MONOBANK_ACQUIRING_TEST_TOKEN is set")
}

func TestAMountedAcquiringRouteWithoutOnEventStopsTheStart(t *testing.T) {
	got := startError(t, map[string]string{"MONOBANK_ACQUIRING_TOKEN": "merchant-token"}, func(cfg *laravelmonobank.Config) {
		cfg.AcquiringWebhookPath = "/pay/mono"
	})
	assertContains(t, got, "OnEvent is nil")
}

func TestRoutesThatAreNotMountedNeedNothing(t *testing.T) {
	starts(t, map[string]string{"MONOBANK_PERSONAL_TOKEN": "personal-token"})
}

// Every API is opt-in: an acquiring-only application needs nothing of the
// personal webhook, though the personal token is set.
func TestAnAcquiringOnlyApplicationNeedsNoPersonalWebhook(t *testing.T) {
	starts(t, map[string]string{
		"MONOBANK_PERSONAL_TOKEN":  "personal-token",
		"MONOBANK_ACQUIRING_TOKEN": "merchant-token",
	}, func(cfg *laravelmonobank.Config) {
		cfg.AcquiringWebhook.OnEvent = onAcquiring
	})
}

// A parameter would match any segment, so the address would no longer be
// secret; the check is on the configuration, so it cannot be bypassed by
// how a route is written.
func TestAWebhookPathWithAParameterStopsTheStart(t *testing.T) {
	got := startError(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.PersonalWebhook.OnEvent = onPersonal
		cfg.PersonalWebhookPath = "/hooks/{secret}"
	})
	assertContains(t, got, "PersonalWebhookPath must be a plain path")

	got = startError(t, map[string]string{"MONOBANK_ACQUIRING_TOKEN": "merchant-token"}, func(cfg *laravelmonobank.Config) {
		cfg.AcquiringWebhook.OnEvent = onAcquiring
		cfg.AcquiringWebhookPath = "/pay/{rest...}"
	})
	assertContains(t, got, "AcquiringWebhookPath must be a plain path")

	got = startError(t, nil, func(cfg *laravelmonobank.Config) {
		cfg.PersonalWebhook.OnEvent = onPersonal
		cfg.PersonalWebhookPath = "hooks/" + webhookSecret
	})
	assertContains(t, got, "PersonalWebhookPath must start with /")
	assertNotContains(t, got, webhookSecret)
}
