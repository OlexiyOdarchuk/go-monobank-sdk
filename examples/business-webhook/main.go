// Command business-webhook receives the payment webhooks of corp-api
// (corp-api.monobank.ua, the API for legal entities) and logs one line for
// each payment event. It uses business.WebhookHandler, which checks the access
// token and the signature of every delivery and reads the event.
//
// It only receives: it does not register the webhook with the bank. The bank
// calls the application's token endpoint while Client.SaveWebhook runs and may
// deliver events right after it, so serve the token endpoint and this
// receiver first, then call SaveWebhook with the same signing secret.
//
// Usage:
//
//	MONO_BUSINESS_SIGNING_SECRET=xxx MONO_BUSINESS_WEBHOOK_TOKEN=yyy \
//		go run ./examples/business-webhook
//
// MONO_BUSINESS_SIGNING_SECRET is the SigningSecret given to SaveWebhook,
// exactly the same text. MONO_BUSINESS_WEBHOOK_TOKEN is the access token that
// the application's token endpoint issued to the bank.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	signingSecret := os.Getenv("MONO_BUSINESS_SIGNING_SECRET")
	if signingSecret == "" {
		return errors.New("MONO_BUSINESS_SIGNING_SECRET env var is required: the signing secret given to SaveWebhook")
	}
	accessToken := os.Getenv("MONO_BUSINESS_WEBHOOK_TOKEN")
	if accessToken == "" {
		return errors.New("MONO_BUSINESS_WEBHOOK_TOKEN env var is required: the access token the application issued to the bank")
	}

	h, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
		SigningSecrets: []string{signingSecret},
		// The application serves its own token endpoint (the TokenURL given
		// to SaveWebhook) and returns here every token it issued that has
		// not expired yet. A fixed list stands in for that store: it works
		// only while the token endpoint keeps issuing this same token. A
		// delivery with any other token is answered 401, and the bank does
		// not repeat it. Tokens runs for every delivery, so keep it fast.
		Tokens: func(context.Context) ([]string, error) {
			return []string{accessToken}, nil
		},
		// The bank waits 15 s for the whole response and does not repeat
		// an event after a 200. So put the work in a queue or a database
		// and return nil once the event is safe there. The handler answers
		// 500 for an error, and the bank delivers the event again.
		//
		// Money counts as received only for an incoming payment with the
		// status DONE that is not a reversal; see business.WebhookEvent.
		OnEvent: func(_ context.Context, e *business.WebhookEvent) error {
			// The amount arrives as a decimal in hryvnias, and Type, not a
			// sign, tells the direction. AmountMoney gives minor units.
			amount, err := e.Payment.AmountMoney()
			if err != nil {
				// A repeated delivery fails the same way, so a real
				// application stores the event for a person to look at.
				// The error text does not contain the amount.
				log.Printf("payment %q (%s): amount: %v", e.Payment.ID, e.Type, err)
				return nil
			}
			// Log only what is needed: the event also holds the
			// counterparty's name and IBAN.
			log.Printf("payment %q: %s, %s", e.Payment.ID, e.Type, amount)
			return nil
		},
		// An event the bank signed but this SDK cannot read. The bank does
		// not repeat it after a 200, so a real application first stores
		// u.Body, which carries personal data. Message has the reason and a
		// link to the SDK's issue tracker with u.Report() filled in: open
		// it, read the report and submit it, so that the SDK learns the
		// event. Nothing is sent automatically.
		OnUnparsed: func(_ context.Context, u *business.UnparsedWebhook) error {
			log.Print(u.Message())
			return nil
		},
		OnError: func(err error) { log.Printf("business webhook: %v", err) },
		// No Dedup is set, so the handler remembers the last 10000 events in
		// memory and answers a repeat 200 without running OnEvent. The bank
		// delivers at least once, and that memory is empty after a restart:
		// make OnEvent safe to run twice, and in production set Dedup,
		// DedupContext or DedupClaim to a store that lasts.
	})
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("/webhooks/monobank-business", h)
	// The handler sets no deadline for reading a request, so set
	// ReadHeaderTimeout and ReadTimeout here.
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() {
		log.Printf("listening on %s", srv.Addr)
		failed <- srv.ListenAndServe()
	}()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	// The handler answers after OnEvent returns, so Shutdown waits for the
	// events in progress: give it more than the default EventTimeout of 30 s.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
