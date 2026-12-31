package skill_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

func TestKeyForOneJar(t *testing.T) {
	r, err := relay.New(relay.Options{
		Accounts: []string{"jar-id"},
		API: &relay.APIOptions{
			IngressURL: "https://relay.example/webhook/random-part",
			StateFile:  filepath.Join(t.TempDir(), "state.json"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(t.Context())
	// In production Keys is bank.New(). Serve r.APIHandler() at the root of
	// its own HTTPS host.
	_, err = webhook.NewHandler(t.Context(), webhook.Options{
		Keys: monobanktest.NewPersonalWebhookSigner(t), Relay: r,
		OnEvent: func(context.Context, *webhook.Response) error { return nil },
		OnError: func(err error) { t.Error(err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	issued, err := r.IssueKey(t.Context(), relay.KeyRequest{
		Name:  "tickets",
		Scope: relay.Filter{Accounts: []string{"jar-id"}, Direction: relay.Credit},
	})
	if err != nil {
		t.Fatal(err)
	}
	// issued.Key.Reveal() goes to the program once. Never log it.
	if issued.Key.Reveal() == "" || issued.Info.Name != "tickets" {
		t.Fatal(issued)
	}
}
