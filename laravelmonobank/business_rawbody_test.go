package laravelmonobank_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/laravelmonobank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// The handler reads the body itself: a signed one that Laravel's parser
// refuses reaches OnUnparsed. A 400 would be final, and the event would be
// lost.
func TestASignedBusinessBodyThatIsNotJSONReachesOnUnparsed(t *testing.T) {
	const body = `{"version":1,`
	var got []string
	client := businessApp(t, &runs{}, func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook.OnUnparsed = func(_ context.Context, u *business.UnparsedWebhook) error {
			got = append(got, string(u.Body))

			return nil
		}
	})
	signer := monobanktest.NewBusinessWebhookSigner(t, businessSigningSecret, businessAccessToken)

	client.Do(signer.Request(t, businessPath, "payment.incoming", []byte(body))).AssertStatus(http.StatusOK)
	if len(got) != 1 || got[0] != body {
		t.Errorf("OnUnparsed got %q, want the signed body once", got)
	}
}

// Laravel's parser refuses a repeated key too; the handler decides on it.
func TestASignedBusinessBodyWithARepeatedKeyReachesOnUnparsed(t *testing.T) {
	var r runs
	var got []string
	client := businessApp(t, &r, func(cfg *laravelmonobank.Config) {
		cfg.BusinessWebhook.OnUnparsed = func(_ context.Context, u *business.UnparsedWebhook) error {
			got = append(got, string(u.Body))

			return nil
		}
	})
	body := strings.Replace(businessBody, `{"version":1,`, `{"version":1,"version":1,`, 1)
	signer := monobanktest.NewBusinessWebhookSigner(t, businessSigningSecret, businessAccessToken)

	client.Do(signer.Request(t, businessPath, "payment.incoming", []byte(body))).AssertStatus(http.StatusOK)
	if len(got) != 1 || got[0] != body || r.count.Load() != 0 {
		t.Errorf("OnUnparsed got %q and OnEvent ran %d times, want the signed body once and 0", got, r.count.Load())
	}
}

// A refused delivery with a valid access token leaves no key in the deduper,
// so the bank's own event with the same payment is still handled.
func TestABusinessEventWithoutAValidSignatureLeavesNoTrace(t *testing.T) {
	var r runs
	own := business.NewMemoryDeduper(8)
	client := businessApp(t, &r, func(cfg *laravelmonobank.Config) { cfg.BusinessWebhook.Dedup = own })
	foreign := monobanktest.NewBusinessWebhookSigner(t, businessSigningSecret, businessAccessToken).
		Request(t, businessPath, "payment.incoming", []byte(businessBody+" ")).Header.Get("X-Bank-Signature")

	for name, change := range map[string]func(h http.Header){
		"missing": func(h http.Header) { h.Del("X-Bank-Signature") },
		"wrong":   func(h http.Header) { h.Set("X-Bank-Signature", strings.Repeat("0", 64)) },
		"foreign": func(h http.Header) { h.Set("X-Bank-Signature", foreign) },
	} {
		req := businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)
		change(req.Header)
		client.Do(req).AssertStatus(http.StatusUnauthorized)
		if own.Len() != 0 || r.count.Load() != 0 {
			t.Errorf("%s signature: %d keys, OnEvent ran %d times, want none", name, own.Len(), r.count.Load())
		}
	}
	client.Do(businessDelivery(t, businessPath, businessSigningSecret, businessAccessToken)).AssertStatus(http.StatusOK)
	if got := r.count.Load(); got != 1 {
		t.Errorf("OnEvent ran %d times, want 1", got)
	}
}
