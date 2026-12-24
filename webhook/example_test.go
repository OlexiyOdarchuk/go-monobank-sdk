package webhook_test

import (
	"context"
	"log"
	"net/http"
	"os"
	"regexp"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func ExampleNewHandler() {
	// bank.Client implements webhook.KeyProvider via /bank/sync.
	keys := bank.New()
	// The last segment of the webhook address given to
	// personal.Client.SetWebHook: at least 32 letters, digits, "-" or "_"
	// that only you and the bank know (openssl rand -hex 32).
	secret := os.Getenv("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET")
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{32,}$`).MatchString(secret) {
		log.Fatal("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET must be at least 32 letters, digits, - or _")
	}

	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys: keys,
		// Repeated deliveries are skipped by default, in the memory of this
		// process. In production set Dedup, DedupContext or DedupClaim to a
		// store that lasts.
		OnEvent: func(_ context.Context, e *webhook.Response) error {
			// bank.Transaction prints masked.
			log.Printf("transaction %v", e.Data.Transaction)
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

	http.Handle("/webhook/"+secret, h)
	log.Fatal(http.ListenAndServe(":8080", nil))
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
	// The signature is valid and the body can be parsed. See "Receiving
	// events" in the package documentation before acting on the event.
}

func ExampleParse() {
	body := []byte(`{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"tx-1","amount":-1234}}}`)
	r, err := webhook.Parse(body)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("transaction %v", r.Data.Transaction)
}
