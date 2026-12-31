package site_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

// region: handler
// newOperations receives the bank's events about new operations. keys is
// bank.New(). save stores an operation and returns quickly.
func newOperations(ctx context.Context, keys webhook.KeyProvider,
	save func(ctx context.Context, account string, tx bank.Transaction) error, report func(error),
) (*webhook.Handler, error) {
	h, err := webhook.NewHandler(ctx, webhook.Options{
		Keys: keys,
		OnEvent: func(ctx context.Context, event *webhook.Response) error {
			// An error here is answered 500, and the bank sends the event again.
			return save(ctx, event.Data.AccountID, event.Data.Transaction)
		},
		OnError: report,
	})
	if err != nil {
		return nil, err
	}
	return h, h.Warm(ctx) // read the bank's key now, not on the first event
}

// endregion

// region: serve
// serve runs the server until ctx ends, then lets the events in progress
// finish. secret is the last part of the address: openssl rand -hex 32.
func serve(ctx context.Context, h *webhook.Handler, secret string) error {
	mux := http.NewServeMux()
	mux.Handle("/webhook/"+secret, h)
	srv := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	return errors.Join(srv.Shutdown(stop), h.WaitForHandlers(stop))
}

// endregion

// region: register
// register gives the bank the address of the webhook and checks that the bank
// kept it. client-info is limited to one call a minute.
func register(ctx context.Context, client *personal.Client, address string) error {
	if err := client.SetWebHook(ctx, address); err != nil {
		return err
	}
	info, err := client.ClientInfo(ctx)
	if err != nil {
		return err
	}
	if info.WebHookURL != address {
		return errors.New("the bank kept another address")
	}
	return nil
}

// endregion

// region: relay
// newRelay passes the events of one webhook on to two programs. ownerToken is
// the token whose webhook it is, jarID the id of the jar from client-info.
func newRelay(ownerToken, jarID string, report func(error)) (*relay.Relay, error) {
	return relay.New(relay.Options{
		// Tells the owner's accounts from those of a shared card.
		Owner: personal.New(ownerToken),
		Targets: []relay.Target{
			// The budget app gets everything.
			{URL: "https://budget.example/webhook/a-long-random-part"},
			// The ticket desk gets only the donations to the jar.
			{
				URL:    "https://tickets.example/webhook/a-long-random-part",
				Filter: relay.Filter{Accounts: []string{jarID}, Direction: relay.Credit},
			},
		},
		OnError: report, // an event that could not be delivered, for example
	})
}

// newRelayHandler receives the events from the bank and gives them to r.
func newRelayHandler(ctx context.Context, keys webhook.KeyProvider, r *relay.Relay, report func(error)) (*webhook.Handler, error) {
	return webhook.NewHandler(ctx, webhook.Options{
		Keys:    keys,
		Relay:   r,
		OnEvent: func(context.Context, *webhook.Response) error { return nil },
		OnError: report,
	})
}

// endregion

// region: relay-api
// newRelayAPI is a relay that programs register with over HTTP, each with its
// own key. Serve r.APIHandler() at the root of a host of its own.
func newRelayAPI(ownerToken, ingress, stateFile string, report func(error)) (*relay.Relay, error) {
	return relay.New(relay.Options{
		Owner: personal.New(ownerToken),
		API: &relay.APIOptions{
			IngressURL: ingress,   // the address given to the bank
			StateFile:  stateFile, // keeps keys and targets after a restart; a secret
		},
		OnError: report,
	})
}

// endregion

// region: relay-client
// joinRelay runs in the program that got a key. It talks to the relay as it
// would to the bank, and receives the events with the usual webhook handler.
func joinRelay(ctx context.Context, relayURL, relayKey, address string) error {
	client := personal.New(relayKey, monobank.WithBaseURL(relayURL))
	defer client.Close()
	return client.SetWebHook(ctx, address)
}

// endregion

const operation = `{"type":"StatementItem","data":{"account":"jar-1","statementItem":{"id":"tx-1","time":%TIME%,"amount":50000,"operationAmount":50000,"currencyCode":980,"comment":"k7qf3m9t"}}}`

func TestOperations(t *testing.T) {
	signer := monobanktest.NewPersonalWebhookSigner(t)
	var saved []string
	h, err := newOperations(t.Context(), signer, func(_ context.Context, account string, tx bank.Transaction) error {
		saved = append(saved, account+"/"+tx.ID)
		return nil
	}, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(strings.ReplaceAll(operation, "%TIME%", nowUnix()))
	for range 2 {
		if code := deliver(h, signer.Request(t, "POST", "/webhook", body)); code != 200 {
			t.Fatal(code)
		}
	}
	if len(saved) != 1 || saved[0] != "jar-1/tx-1" {
		t.Fatal(saved)
	}
}

var _ = serve // it listens on a fixed port, so the tests only compile it

func TestRegister(t *testing.T) {
	const address = "https://app.example/webhook/secret"
	s := monobanktest.NewServer(t)
	s.Handle("POST", "/personal/webhook", monobanktest.JSON(`{"status":"ok"}`))
	answers(t, s, "GET", "/personal/client-info",
		`{"clientId":"demo","webHookUrl":"`+address+`","accounts":[]}`, `{"clientId":"demo","webHookUrl":"","accounts":[]}`)
	client := personal.New("fake", s.Option())
	defer client.Close()
	if err := register(t.Context(), client, address); err != nil {
		t.Fatal(err)
	}
	if err := register(t.Context(), client, address); err == nil {
		t.Fatal("the address was not kept, and there is no error")
	}
}

func TestRelay(t *testing.T) {
	report := func(err error) { t.Log(err) }
	if _, err := newRelay("fake", "jar-1", report); err != nil {
		t.Fatal(err)
	}
	if _, err := newRelayAPI("fake", "https://hooks.example/webhook/secret", t.TempDir()+"/relay.json", report); err != nil {
		t.Fatal(err)
	}

	// A program behind a relay checks the event with the bank's key.
	signer := monobanktest.NewPersonalWebhookSigner(t)
	got := make(chan string, 1)
	desk, err := newOperations(t.Context(), signer, func(_ context.Context, _ string, tx bank.Transaction) error {
		got <- tx.Comment
		return nil
	}, report)
	if err != nil {
		t.Fatal(err)
	}
	target := httptest.NewServer(desk)
	defer target.Close()
	r, err := relay.New(relay.Options{
		Accounts: []string{"jar-1"},
		Targets:  []relay.Target{{URL: target.URL, Filter: relay.Filter{Accounts: []string{"jar-1"}, Direction: relay.Credit}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := newRelayHandler(t.Context(), signer, r, report)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(strings.ReplaceAll(operation, "%TIME%", nowUnix()))
	if code := deliver(h, signer.Request(t, "POST", "/webhook", body)); code != 200 {
		t.Fatal(code)
	}
	if err := r.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if comment := <-got; comment != "k7qf3m9t" {
		t.Fatal(comment)
	}

	s := monobanktest.NewServer(t)
	s.Handle("POST", "/personal/webhook", monobanktest.JSON(`{"status":"ok"}`))
	if err := joinRelay(t.Context(), s.URL(), "mrk_fake", "https://tickets.example/webhook/secret"); err != nil {
		t.Fatal(err)
	}
}
