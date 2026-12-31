// Command business-webhook receives the payment webhooks of corp-api
// (corp-api.monobank.ua, the API for legal entities) and logs one line for
// each payment event. It serves the two addresses the bank calls:
// business.TokenHandler issues the access tokens, and business.WebhookHandler
// checks the token and the signature of every delivery and reads the event.
//
// It does not register the webhook with the bank. The bank calls the token
// endpoint while Client.SaveWebhook runs and may deliver events right after
// it, so start this program first, then call SaveWebhook with the same login
// and secrets.
//
// Usage:
//
//	MONO_BUSINESS_WEBHOOK_LOGIN=xxx MONO_BUSINESS_TOKEN_SECRET=yyy \
//		MONO_BUSINESS_SIGNING_SECRET=zzz go run ./examples/business-webhook
//
// The three are the Login, TokenSecret and SigningSecret given to
// SaveWebhook, exactly the same text. The two secrets differ, and
// MONO_BUSINESS_TOKEN_SECRET is at least 32 bytes long.
//
// On SIGTERM or an interrupt the program waits up to 45 s for the events in
// progress; a second signal ends it at once. In a container set a grace
// period longer than 45 s. The defaults are too short: Docker gives 10 s
// (docker stop --timeout, stop_grace_period), Kubernetes 30 s
// (terminationGracePeriodSeconds).
package main

import (
	"context"
	"errors"
	"fmt"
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
	// The token endpoint: the TokenURL given to SaveWebhook. It keeps no
	// tokens but computes them from the secret, so a restart or a second
	// instance with the same secret accepts the tokens already issued. A
	// missing or short secret is refused here.
	tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
		Credentials: []business.TokenCredentials{{
			Login:       os.Getenv("MONO_BUSINESS_WEBHOOK_LOGIN"),
			TokenSecret: os.Getenv("MONO_BUSINESS_TOKEN_SECRET"),
		}},
		OnError: func(err error) { log.Printf("business token endpoint: %v", err) },
	})
	if err != nil {
		return fmt.Errorf("MONO_BUSINESS_WEBHOOK_LOGIN and MONO_BUSINESS_TOKEN_SECRET env vars: %w", err)
	}

	h, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
		SigningSecrets: []string{signingSecret},
		// The tokens the token endpoint issued that are still in force.
		Tokens: tokens.Tokens,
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
		// No Dedup is set, so the handler remembers the last 100 000 events in
		// memory and answers a repeat 200 without running OnEvent. The bank
		// delivers at least once, and that memory is empty after a restart:
		// make OnEvent safe to run twice, and in production set Dedup,
		// DedupContext or DedupClaim to a store that lasts.
	})
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.Handle("/webhooks/monobank-business/token", tokens)
	mux.Handle("/webhooks/monobank-business", h)
	// Bound headers and provide a fallback for wrappers that hide deadlines.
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
	stop() // a second signal ends the process at once

	// Let the events in progress finish: give them 15 s more than the default
	// EventTimeout of 30 s, for the waits around the function. Over HTTP/2
	// Shutdown does not wait for an event whose connection the bank has
	// closed; WaitForHandlers does.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	return errors.Join(srv.Shutdown(shutdownCtx), h.WaitForHandlers(shutdownCtx))
}
