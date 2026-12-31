package webhook_test

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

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

	mux := http.NewServeMux()
	mux.Handle("/webhook/"+secret, h)
	srv := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	<-stopping.Done()
	stop() // a second signal ends the process at once

	// Let the events in progress finish. Shutdown does not wait for all of
	// them over HTTP/2, so WaitForHandlers comes after it. Give both
	// 15 s more than the default EventTimeout of 30 s, and the container a
	// grace period longer than that. The defaults are too short: Docker gives
	// 10 s (docker stop --timeout, stop_grace_period), Kubernetes 30 s
	// (terminationGracePeriodSeconds).
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Print(err)
	}
	if err := h.WaitForHandlers(ctx); err != nil {
		log.Print(err)
	}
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
