// Command webhook receives signed monobank personal-API webhooks and
// prints a one-line summary of each transaction. It uses webhook.Handler
// which takes care of signature verification, key rotation and parsing.
//
// MONO_ACCOUNT_IDS holds the account and jar ids (from client-info) to
// process events for, comma-separated. Events for any other account are
// acknowledged and skipped.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func sanitizeForLog(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func main() {
	mine := map[string]bool{}
	for _, id := range strings.Split(os.Getenv("MONO_ACCOUNT_IDS"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			mine[id] = true
		}
	}
	if len(mine) == 0 {
		log.Fatal("set MONO_ACCOUNT_IDS to the account and jar ids to process events for, comma-separated")
	}

	keys := bank.New()

	h, err := webhook.NewHandler(context.Background(), webhook.Options{
		Keys: keys,
		OnEvent: func(_ context.Context, event *webhook.Response) error {
			// Check the account before acting on the event.
			if !mine[event.Data.AccountID] {
				return nil
			}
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
	mux.Handle("/webhook", h)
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
	log.Printf("listening on %s", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
