// Command webhook receives signed monobank personal-API webhooks and
// prints a one-line summary of each transaction. It uses webhook.Handler
// which takes care of signature verification, key rotation and parsing.
//
// MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET is the last segment of the webhook
// address: at least 32 letters, digits, "-" or "_" that only you and the
// bank know. Generate it once (openssl rand -hex 32) and give the bank the
// full address:
//
//	if err := personal.New(token).SetWebHook(ctx, "https://example.com/webhook/"+secret); err != nil {
//		log.Fatal(err)
//	}
//
// On SIGTERM or an interrupt the program waits up to 40 s for the events in
// progress; a second signal ends it at once. In a container set a grace
// period longer than 40 s. The defaults are too short: Docker gives 10 s
// (docker stop --timeout, stop_grace_period), Kubernetes 30 s
// (terminationGracePeriodSeconds).
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// The secret becomes part of a ServeMux pattern, so it must not be empty
// (that would match all of /webhook/) and must not contain "/" or "{".
var secretFormat = regexp.MustCompile(`^[A-Za-z0-9_-]{32,}$`)

func sanitizeForLog(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func main() {
	secret := os.Getenv("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET")
	if !secretFormat.MatchString(secret) {
		log.Fatal("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET must be at least 32 letters, digits, - or _, for example from: openssl rand -hex 32")
	}

	keys := bank.New()

	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys: keys,
		// Repeated deliveries are skipped by default, in the memory of this
		// process. In production set Dedup, DedupContext or DedupClaim to a
		// store that lasts.
		OnEvent: func(_ context.Context, event *webhook.Response) error {
			// bank.Transaction prints masked: the amount and ids stay,
			// the description, comment and counterparty do not. Do not
			// log the account id or the description yourself.
			log.Printf("transaction %v", event.Data.Transaction)
			return nil
		},
		OnError: func(err error) { log.Printf("webhook: %s", sanitizeForLog(err.Error())) },
	})
	if err != nil {
		log.Fatal(sanitizeForLog(err.Error()))
	}
	// NewHandler does no network I/O; without this the key would be
	// fetched on the first webhook. Warm fails fast at startup instead.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.Warm(ctx); err != nil {
		log.Fatal(sanitizeForLog(err.Error()))
	}

	mux := http.NewServeMux()
	mux.Handle("/webhook/"+secret, h)
	// ReadHeaderTimeout is required to defend against Slowloris-style
	// header-by-header attacks. http.ListenAndServe's default Server
	// leaves all timeouts at zero (unlimited) — fine for development,
	// dangerous for production.
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if err := serve(srv, h); err != nil {
		log.Fatal(err)
	}
}

// serve runs srv until SIGTERM or an interrupt, then lets the events in
// progress finish.
func serve(srv *http.Server, h *webhook.Handler) error {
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

	// Let the events in progress finish: give them 10 s more than the default
	// EventTimeout of 30 s, for the waits around the function. Over HTTP/2
	// Shutdown does not wait for an event whose connection the bank has
	// closed; WaitForHandlers does.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	return errors.Join(srv.Shutdown(shutdownCtx), h.WaitForHandlers(shutdownCtx))
}
