package skill_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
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
			// The invoice ID CreateInvoice returned, and the amount and the
			// currency of the order. An equal reference is not enough.
			if inv.InvoiceID != "demo" || inv.Amount.Minor != 4200 || inv.Currency != 980 ||
				inv.Status != acquiring.InvoiceSuccess {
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
		Amount: money.Money{Minor: 4200, Code: 980}, Currency: 980,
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
