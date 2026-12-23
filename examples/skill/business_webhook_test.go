package skill_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestBusinessPaymentDelivery(t *testing.T) {
	signer := monobanktest.NewBusinessWebhookSigner(t, "signing-secret", "access-token")
	calls := 0
	handler, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
		SigningSecrets: []string{"signing-secret"},
		Tokens: func(context.Context) ([]string, error) {
			return []string{"access-token"}, nil
		},
		OnEvent: func(_ context.Context, e *business.WebhookEvent) error {
			// The webhook amount is a decimal in hryvnias; the statement has
			// kopiykas. AmountMoney converts without a float.
			amount, err := e.Payment.AmountMoney()
			if err != nil {
				return err
			}
			received := e.Type == business.WebhookPaymentIncoming &&
				e.Payment.Status == business.OperationDone && !e.Payment.Reverse
			if !received || amount.Minor != 150000 {
				t.Error("unexpected payment")
			}
			calls++
			return nil
		},
		OnUnparsed: func(_ context.Context, u *business.UnparsedWebhook) error {
			t.Errorf("unreadable event: %s", u.Reason)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"payment":{"id":"payment_123","time":1789043696,` +
		`"amount":1500.00,"currencyCode":"UAH","reverse":false,"status":"DONE"}}`)
	for range 2 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, signer.Request(t, "/webhook", "payment.incoming", body))
		if rec.Code != 200 {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("processed %d events", calls)
	}
}
