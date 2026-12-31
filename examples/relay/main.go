// Command relay receives the webhook of one personal token and passes its
// events on to two programs: a budget app gets the money that comes in, and the
// ticket desk of a charity event gets the donations of 500 UAH or more to the
// jar of the event. monobank keeps one webhook per token, so without a relay
// only one of them could have it.
//
// Usage:
//
//	MONO_TOKEN=xxx EVENT_JAR_ID=yyy \
//	MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET=$(openssl rand -hex 32) \
//	BUDGET_WEBHOOK=https://budget.example/mono/hook \
//	TICKETS_WEBHOOK=https://tickets.example/mono/hook \
//		go run ./examples/relay
//
// Keep the path secret the same between runs and give the bank the address
// https://<your host>/webhook/<secret> with personal.Client.SetWebHook. Each
// program checks the signature of an event with the bank's key, as if the bank
// had called it: examples/webhook works as a target unchanged.
//
// Connect applications to one relay directly, not through a chain of relays.
//
// On SIGTERM or an interrupt the program needs up to 55 s: 10 s for the
// deliveries in the queue, then 45 s for the events in progress. Set the grace
// period of a container longer than that. The defaults are too short: Docker
// gives 10 s, Kubernetes 30 s.
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

var secretFormat = regexp.MustCompile(`^[A-Za-z0-9_-]{32,}$`)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	token, jarID := os.Getenv("MONO_TOKEN"), os.Getenv("EVENT_JAR_ID")
	secret := os.Getenv("MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET")
	if token == "" || jarID == "" || !secretFormat.MatchString(secret) {
		return errors.New("MONO_TOKEN, EVENT_JAR_ID and MONOBANK_PERSONAL_WEBHOOK_PATH_SECRET" +
			" (at least 32 letters, digits, - or _) env vars are required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	r, err := relay.New(options(token, jarID, os.Getenv("BUDGET_WEBHOOK"), os.Getenv("TICKETS_WEBHOOK")))
	if err != nil {
		return err
	}
	h, err := webhook.NewHandler(ctx, webhook.Options{
		Keys:  bank.New(),
		Relay: r,
		// The work of this program itself. The answer to the bank does not wait
		// for the targets.
		OnEvent: func(context.Context, *webhook.Response) error { return nil },
		OnError: func(err error) { log.Printf("webhook: %v", err) },
	})
	if err != nil {
		return err
	}
	if err := h.Warm(ctx); err != nil {
		return err
	}
	listener, err := listen(ctx, ":8080")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/webhook/"+secret, h)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	stop() // a second signal ends the process at once

	// The relay first: from here on the bank gets 503 and delivers the event
	// again later. Then the server, and the events that it does not wait for.
	relayCtx, cancelRelay := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelRelay()
	relayErr := r.Shutdown(relayCtx)
	// 15 s more than the default EventTimeout of 30 s.
	serverCtx, cancelServer := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancelServer()

	return errors.Join(relayErr, srv.Shutdown(serverCtx), h.WaitForHandlers(serverCtx))
}

// options has the two programs. Each sees the personal data of the events that
// its filter lets through: tell the people who run them.
func options(token, jarID, budgetURL, ticketsURL string) relay.Options {
	ticket := int64(500_00)

	return relay.Options{
		// Whose events: those of the owner's accounts and jars. To miss none,
		// list the ids in Accounts too: a listed id needs no request to the bank.
		Owner:    personal.New(token),
		Accounts: []string{jarID},
		Targets: []relay.Target{
			{URL: budgetURL, Filter: relay.Filter{Direction: relay.Credit}},
			{URL: ticketsURL, Filter: relay.Filter{
				Accounts:      []string{jarID},
				Direction:     relay.Credit,
				MinAmount:     &ticket,
				CurrencyCodes: []currency.Code{currency.UAH},
			}},
		},
		OnError: func(err error) { log.Printf("relay: %v", err) },
	}
}

// listen waits up to 30 s for the port. While the process before this one
// stops, its port is in use for longer than the relay's state file, if there is
// one. Windows has another error for a port in use, which ends the wait at once.
func listen(ctx context.Context, addr string) (net.Listener, error) {
	var config net.ListenConfig
	deadline := time.Now().Add(30 * time.Second)
	for {
		listener, err := config.Listen(ctx, "tcp", addr)
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) || time.Now().After(deadline) {
			return listener, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
