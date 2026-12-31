package monobanktest_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// A test of the receiver of personal webhooks, without the bank.
func ExampleNewPersonalWebhookSigner() {
	// The body of func TestWebhook(t *testing.T).
	_ = func(t *testing.T) {
		signer := monobanktest.NewPersonalWebhookSigner(t)
		srv := monobanktest.NewServer(t).WithPersonalWebhookKey(signer) // GET /bank/sync

		var got *webhook.Response
		handler, err := webhook.NewHandler(t.Context(), webhook.Options{
			Keys: bank.New(srv.Option()), // or Keys: signer, without a server
			OnEvent: func(_ context.Context, event *webhook.Response) error {
				got = event

				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		body := []byte(`{"type":"StatementItem","data":{"account":"jar-id","statementItem":` +
			`{"id":"tx-1","time":1789043696,"amount":10000,"currencyCode":980}}}`)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/hook", body))
		if rec.Code != http.StatusOK || got == nil || got.Data.Transaction.ID != "tx-1" {
			t.Fatalf("status %d, event %v", rec.Code, got)
		}
	}
}
