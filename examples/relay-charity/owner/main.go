// Command owner is the side of the owner of a jar: a program, such as a ticket
// desk or a screen with donations, sees the payments into one jar and never
// gets the bank token. The other side is the program in the directory above.
//
// It runs a webhook relay with the owner's token and issues one relay key whose
// scope is credits to that jar. The key is written to a file once. Give it to
// the program over a private channel and delete the file: the relay keeps only
// a hash of the key and cannot show it again.
//
// With the key the program gets the events of its scope as the bank sent them:
// the amount, the comment, often the payer's name in the description, and the
// balance of the jar after the payment. client-info of the relay gives it only
// the id and the name of the key and the webhook it registered, and whoami
// the scope: no accounts, no other balances and no statement.
//
//	MONO_TOKEN    the owner's bank token
//	EVENT_JAR_ID  the id of the jar in client-info
//	INGRESS_URL   where the bank reaches this program: https, with a path
//	              nobody can guess, https://relay.example/webhook/<random part>
//	STATE_FILE    keys and registered URLs; keep it as a secret
//	KEY_FILE      a file that does not exist yet, for the new key
//
// The bank's requests go to port 8080. The API for programs is on port 8081: put
// it behind an https host of its own, at the root, which is RELAY_URL of the
// program. Then give the bank INGRESS_URL once with
// personal.Client.SetWebHook.
//
// On SIGTERM or an interrupt the program needs up to 55 s; set the grace period
// of a container longer than that.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

// keyName tells the key from others that this relay may hold.
const keyName = "tickets"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	var env [5]string
	for i, name := range []string{"MONO_TOKEN", "EVENT_JAR_ID", "INGRESS_URL", "STATE_FILE", "KEY_FILE"} {
		if env[i] = os.Getenv(name); env[i] == "" {
			return fmt.Errorf("%s env var is required", name)
		}
	}
	token, jarID, ingress, stateFile, keyFile := env[0], env[1], env[2], env[3], env[4]
	u, err := url.Parse(ingress)
	if err != nil || u.Scheme != "https" || len(u.Path) < 33 {
		return errors.New("INGRESS_URL must be an https URL with a long random part in its path")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := personal.New(token)
	defer client.Close()
	r, h, err := newRelay(ctx, client, bank.New(), jarID, ingress, stateFile)
	if err != nil {
		return err
	}
	issued, err := issueKey(ctx, r, jarID, keyFile)
	if err != nil {
		return err
	}
	if issued {
		// The path is the owner's own setting. The key itself is never logged.
		fmt.Println("The relay key is in KEY_FILE. Give it to the program and delete the file.")
	}
	if err := h.Warm(ctx); err != nil {
		return err
	}

	hook := http.NewServeMux()
	hook.Handle(u.Path, h)
	return serve(ctx, stop, r, h, newServer(":8080", hook), newServer(":8081", r.APIHandler()))
}

// newRelay builds the relay and the handler of the bank's webhook.
func newRelay(ctx context.Context, owner relay.ClientInfoReader, keys webhook.KeyProvider,
	jarID, ingress, stateFile string,
) (*relay.Relay, *webhook.Handler, error) {
	r, err := relay.New(relay.Options{
		Owner: owner,
		// A listed id needs no request to the bank, so no donation is missed.
		Accounts: []string{jarID},
		API:      &relay.APIOptions{IngressURL: ingress, StateFile: stateFile},
		OnError:  func(err error) { log.Printf("relay: %v", err) },
	})
	if err != nil {
		return nil, nil, err
	}
	h, err := webhook.NewHandler(ctx, webhook.Options{
		Keys:    keys,
		Relay:   r,
		OnEvent: func(context.Context, *webhook.Response) error { return nil },
		OnError: func(err error) { log.Printf("webhook: %v", err) },
	})

	return r, h, err
}

// issueKey issues the key on the first start and writes it to keyFile, which
// must not exist. Later it only sees that the key has the scope of jarID.
func issueKey(ctx context.Context, r *relay.Relay, jarID, keyFile string) (issued bool, err error) {
	scope := relay.Filter{Accounts: []string{jarID}, Direction: relay.Credit}
	keys, err := r.Keys()
	if err != nil {
		return false, err
	}
	if i := slices.IndexFunc(keys, func(k relay.KeyInfo) bool { return k.Name == keyName }); i >= 0 {
		_, err := r.UpdateKey(ctx, keys[i].ID, relay.KeyUpdate{Scope: &scope})

		return false, err
	}

	file, err := os.OpenFile(keyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	key, err := r.IssueKey(ctx, relay.KeyRequest{Name: keyName, Scope: scope})
	if err != nil {
		return false, errors.Join(err, file.Close(), os.Remove(keyFile))
	}
	_, err = file.WriteString(key.Key.Reveal() + "\n")
	if err = errors.Join(err, file.Close()); err != nil {
		// Nobody has the key, so take it back: the next start issues another.
		return false, errors.Join(err, r.RevokeKey(ctx, key.Info.ID), os.Remove(keyFile))
	}

	return true, nil
}

func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr: addr, Handler: h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}
}

// serve runs both servers until ctx ends or one of them fails, then stops: the
// relay first, so that the bank gets 503 and delivers the event again later,
// then the servers and the events in progress.
func serve(ctx context.Context, stop func(), r *relay.Relay, h *webhook.Handler, servers ...*http.Server) error {
	failed := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { failed <- srv.ListenAndServe() }()
	}
	var err error
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	stop() // a second signal ends the process at once

	relayCtx, cancelRelay := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelRelay()
	err = errors.Join(err, r.Shutdown(relayCtx))
	// 15 s more than the default EventTimeout of 30 s.
	serverCtx, cancelServer := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancelServer()
	for _, srv := range servers {
		err = errors.Join(err, srv.Shutdown(serverCtx))
	}

	return errors.Join(err, h.WaitForHandlers(serverCtx))
}
