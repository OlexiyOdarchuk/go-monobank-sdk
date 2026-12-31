package laravelmonobank_test

import (
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// holder keeps a Monobank in unexported fields, where fmt prints the
// fields without calling methods.
type holder struct {
	value laravelmonobank.Monobank
	ptr   *laravelmonobank.Monobank
}

// printed returns v as fmt and slog print it: every verb, wrapped by
// fmt.Errorf with %w, and through the text and JSON handlers.
func printed(t *testing.T, v any) []string {
	t.Helper()
	// Built at run time: vet rejects %w with an argument that is not an
	// error, and that is one of the cases checked here.
	wrap := "%" + "w"
	shown := []string{fmt.Errorf(wrap, v).Error()}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d", "%p"} {
		shown = append(shown, fmt.Sprintf(verb, v))
	}
	var text, js strings.Builder
	slog.New(slog.NewTextHandler(&text, nil)).Info("printed", "v", v)
	slog.New(slog.NewJSONHandler(&js, nil)).Info("printed", "v", v)

	return append(shown, text.String(), js.String())
}

func TestPrintsMaskedInNestedStruct(t *testing.T) {
	m := laravelmonobank.From(webhookApp(t, &runs{}, monobanktest.NewAcquiringWebhookSigner(t)).Context())
	values := []any{m, *m, holder{value: *m}, &holder{value: *m}, holder{ptr: m}, &holder{ptr: m}}
	for _, v := range values {
		for _, shown := range printed(t, v) {
			for _, secret := range []string{webhookSecret, acquiringSecret} {
				assertNotContains(t, shown, secret)
				assertNotContains(t, shown, hex.EncodeToString([]byte(secret)))
			}
		}
	}
}

func TestPrintsZeroAndNilMonobank(t *testing.T) {
	var none *laravelmonobank.Monobank
	assertContains(t, fmt.Sprint(none), "<nil>")
	assertContains(t, none.LogValue().String(), "<nil>")
	// fmt and slog recover a panic in Format or LogValue and print it.
	for _, v := range []any{none, &laravelmonobank.Monobank{}, laravelmonobank.Monobank{}, holder{}, &holder{}} {
		for _, shown := range printed(t, v) {
			assertNotContains(t, shown, "PANIC")
		}
	}
}

func TestPrintsNoSecretOfTheBusinessRoute(t *testing.T) {
	m := laravelmonobank.From(businessApp(t, &runs{}).Context())
	for _, v := range []any{m, *m, holder{value: *m}, holder{ptr: m}} {
		for _, shown := range printed(t, v) {
			assertNotContains(t, shown, businessSigningSecret)
			assertNotContains(t, shown, hex.EncodeToString([]byte(businessSigningSecret)))
		}
	}
	assertContains(t, m.LogValue().String(), "business_webhook=true")
}

func TestAConfigPrintsItsMaskedView(t *testing.T) {
	const secret = "config-secret"
	cfg := laravelmonobank.Config{
		PersonalToken: secret, AcquiringToken: secret, AcquiringTestToken: secret, BusinessToken: secret,
		InstallmentStoreID: "the-store", InstallmentSecret: secret,
		PersonalWebhookPathSecret: secret, AcquiringWebhookPathSecret: secret,
	}
	cfg.BusinessWebhook.SigningSecrets = []string{secret}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%t", "%c", "%b", "%o", "%e", "%U"} {
		for _, v := range []any{cfg, &cfg} {
			if got, want := fmt.Sprintf(verb, v), cfg.LogValue().String(); got != want {
				t.Errorf("%s of %T: got %q, want %q", verb, v, got, want)
			}
		}
	}
	view := cfg.LogValue().String()
	assertNotContains(t, view, secret)
	assertContains(t, view, "the-store")
	if got := strings.Count(view, "***"); got != 7 {
		t.Errorf("%d masked fields in %q, want 7", got, view)
	}
}
