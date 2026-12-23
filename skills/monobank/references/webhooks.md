# Payments and verified deliveries

For a checkout store the order reference, expected amount and currency. Create an
invoice with `acquiring.Client.CreateInvoice`, save the invoice ID and direct the
buyer to PageURL. A hold still needs capture with `acquiring.Client.FinalizeInvoice`.
Before fulfillment check the verified event or `acquiring.Client.InvoiceStatus`
against the saved order and payment state. Events may arrive out of order: the one
with the larger `modifiedDate` is current. Compare `modifiedDate` with what you
stored, and never let an event with an older `modifiedDate` overwrite a newer state.

| Delivery | Entry point | Verification material |
| --- | --- | --- |
| Personal statement | `webhook.NewHandler` | Bank key from `bank.New` |
| Corporate request | `corporate.NewBankRequestHandler` | Bank key and original request |
| Acquiring invoice | `acquiring.NewWebhookHandler` | Merchant public key from the acquiring client |
| Installment callback | `installment.NewCallbackHandler` | Store secret |

Verify the original bytes before trusting any fields. Re-encoding JSON can change
the signed bytes. Keep the personal callback path secret and restrict accepted
accounts. The personal bank request can time out after five seconds and return after
60 and 600 seconds. If the third attempt gets no answer too, monobank switches the
personal webhook off, and it has to be set again with `personal.Client.SetWebHook`.
Persist work promptly. A memory deduper only covers one process until eviction or
restart. For multiple replicas, use a shared atomic claim and make the business
transition idempotent. Distinct invoice updates can share an ID.

This test signs the same body twice. Both deliveries get a successful response,
and the handler processes the payload once.

<!-- example: webhooks -->
```go
package skill_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestInvoiceDelivery(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	s := monobanktest.NewServer(t).WithAcquiringPubKey(signer)
	c := acquiring.New("fake", s.Option())
	defer c.Close()
	calls := 0
	handler, err := acquiring.NewWebhookHandler(t.Context(), acquiring.WebhookHandlerOptions{
		Keys:  c,
		Dedup: acquiring.NewMemoryDeduper(16),
		OnEvent: func(_ context.Context, inv *acquiring.InvoiceStatusResponse) error {
			if inv.InvoiceID != "demo" || inv.Status != acquiring.InvoiceSuccess {
				t.Error("unexpected invoice")
			}
			calls++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := signer.MarshalBody(t, acquiring.InvoiceStatusResponse{
		InvoiceID: "demo", Status: acquiring.InvoiceSuccess,
	})
	for range 2 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, signer.Request(t, "POST", "/hook", body))
		if rec.Code != 200 {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("processed %d events", calls)
	}
}
```
