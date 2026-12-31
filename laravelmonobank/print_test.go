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
	var cfg laravelmonobank.Config
	m := laravelmonobank.From(businessApp(t, &runs{}, func(c *laravelmonobank.Config) { cfg = *c }).Context())
	for _, v := range []any{m, *m, holder{value: *m}, holder{ptr: m}} {
		for _, shown := range printed(t, v) {
			assertNotContains(t, shown, businessSigningSecret)
			assertNotContains(t, shown, hex.EncodeToString([]byte(businessSigningSecret)))
		}
	}
	assertContains(t, m.LogValue().String(), "business_webhook=true")
	for _, shown := range []string{fmt.Sprintf("%v %+v %#v", cfg, &cfg, cfg), cfg.LogValue().String()} {
		assertNotContains(t, shown, businessSigningSecret)
	}
}
