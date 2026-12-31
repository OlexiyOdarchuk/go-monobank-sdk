package business

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestWebhookHandler_Undocumented(t *testing.T) {
	signer := monobanktest.NewBusinessWebhookSigner(t, whhSecret, whhToken)
	by := func(s *monobanktest.BusinessWebhookSigner, eventType, body string) *http.Request {
		return s.Request(t, "/webhook", eventType, []byte(body))
	}
	signed := func(body string) *http.Request { return by(signer, "payment.incoming", body) }
	without := func(header string) func(string) *http.Request {
		return func(body string) *http.Request {
			r := signed(body)
			if r.Header.Get(header) == "" {
				t.Fatalf("no %s to take away", header)
			}
			r.Header.Del(header)

			return r
		}
	}
	handler := func(result error) func() http.Handler {
		return func() http.Handler {
			return newRun(t, func(o *WebhookHandlerOptions) {
				o.OnEvent = func(_ context.Context, e *WebhookEvent) error { e.Payment.Status = "changed"; return result }
				o.OnUnparsed = func(_ context.Context, u *UnparsedWebhook) error { clear(u.Body); return result }
			}).WebhookHandler
		}
	}
	forgeries := map[string]func(string) *http.Request{
		"missing token":     without("Authorization"),
		"missing signature": without(headerWebhookSignature),
		"foreign token": func(body string) *http.Request {
			return by(monobanktest.NewBusinessWebhookSigner(t, whhSecret, "another"), "payment.incoming", body)
		},
		"foreign signature": func(body string) *http.Request {
			return by(monobanktest.NewBusinessWebhookSigner(t, "another", whhToken), "payment.incoming", body)
		},
		"of another body": func(body string) *http.Request {
			r, other := signed(body), signed(body+" ")
			r.Header = other.Header

			return r
		},
	}
	const at = "webhook:business "
	broken := strings.Replace(whStatusBody("SECRET", "DONE"), `"reverse":false`, `"reverse":"SECRET"`, 1)
	newStatus := whStatusBody("SECRET", "NEW_STATUS")
	undoctest.Receiver(t, handler(nil), signed, map[string]undoctest.Delivery{
		"new status": undoctest.Signed(newStatus, 200, at+`unknown-value "payment.status" decoded-as-unknown 200`),
		"broken":     undoctest.Signed(broken, 200, at+`unparsed "payment.reverse" answered-200-to-OnUnparsed 200`),
		// The amount may come as text, and the version is not read.
		"text amount": undoctest.Signed(strings.Replace(broken, `"amount":1.00`, `"amount":"1.00"`, 1), 200, at+`unparsed "payment.reverse" answered-200-to-OnUnparsed 200`),
		"new field": undoctest.Signed(strings.Replace(whStatusBody("SECRET", "DONE"), `{"id"`, `{"SECRET":1.5,"id"`, 1), 200,
			at+`new-field "payment.?" decoded-as-unknown 200`),
		"version":   undoctest.Signed(`{"version":"2","payment":{}}`, 200),
		"no status": undoctest.Signed(whStatusBody("SECRET", ""), 200),
		"known":     undoctest.Signed(whStatusBody("SECRET", "DONE"), 200),
	}, forgeries)
	undoctest.Receiver(t, handler(assert.AnError), signed, map[string]undoctest.Delivery{
		"it fails":     undoctest.Signed(broken, 500, at+`unparsed "payment.reverse" answered-500 500`),
		"value, fails": undoctest.Signed(newStatus, 500, at+`unknown-value "payment.status" decoded-as-unknown 500`),
	}, forgeries)

	// The type of an event is in a header, which a report has no place for.
	for _, body := range []string{newStatus, broken} {
		status, reports := undoctest.Serve(t, handler(nil)(), by(signer, "payment.new", body))
		assert.Equal(t, 200, status)
		assert.Empty(t, reports)
	}

	assert.Zero(t, webhookDelivery(http.Header{}, nil).Via, "the secrets come from the application")
}

func TestWebhookModels_Described(t *testing.T) {
	assert.Empty(t, webhookModels().Undescribed(reflect.TypeFor[webhookBody]()))
}

func TestWebhookBody_PrintsNoSecrets(t *testing.T) {
	b := webhookBody{Version: []byte(`"SECRET"`), Payment: WebhookPayment{ID: "pay", CompanyIBAN: "SECRET", CounterName: "SECRET"}}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		assert.NotContains(t, fmt.Sprintf(verb, b), "SECRET", verb)
	}
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "body", b)
	assert.NotContains(t, log.String(), "SECRET")
	assert.Contains(t, log.String(), `"id":"pay"`)
}
