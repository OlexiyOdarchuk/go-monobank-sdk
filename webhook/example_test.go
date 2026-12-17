package webhook_test

import (
	"context"
	"log"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func ExampleNewHandler() {
	// bank.Client implements webhook.KeyProvider via /bank/sync.
	keys := bank.New()
	// The account and jar ids from client-info that events are expected for.
	mine := map[string]bool{"your-account-id": true}

	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys:  keys,
		Dedup: webhook.NewMemoryDeduper(1024),
		OnEvent: func(_ context.Context, e *webhook.Response) error {
			if !mine[e.Data.AccountID] {
				return nil // acknowledged, not processed
			}
			t := e.Data.Transaction
			log.Printf("%s · %d %d", e.Data.AccountID, t.Amount, t.Currency)
			return nil
		},
		OnError: func(err error) { log.Printf("webhook: %v", err) },
	})
	if err != nil {
		log.Fatal(err)
	}
	// NewHandler does no network I/O. To fail at startup when the bank
	// key cannot be fetched, load it now instead of on the first POST.
	if err := h.Warm(context.Background()); err != nil {
		log.Fatal(err)
	}

	http.Handle("/webhook", h)
	_ = http.ListenAndServe(":8080", nil)
}

func ExampleVerify() {
	// Webhook callbacks come signed in the X-Sign header. Use the
	// PubKey from bank.Client.ServerKey for verification; cache the
	// key and re-fetch when X-Key-Id stops matching.
	body := []byte(`{"type":"StatementItem","data":{}}`)
	xSign := "..." // r.Header.Get("X-Sign")

	keys := bank.New()
	sk, err := keys.ServerKey(context.Background())
	if err != nil {
		log.Fatal(err)
	}

	if err := webhook.Verify(sk.PubKey, body, xSign); err != nil {
		log.Printf("invalid signature: %v", err)
		return
	}
	// The body comes from monobank. Parse it and check that its account
	// is one of yours before acting on it.
}

func ExampleParse() {
	body := []byte(`{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"tx-1","amount":-1234}}}`)
	r, err := webhook.Parse(body)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%s · amount %d", r.Data.AccountID, r.Data.Transaction.Amount)
}
