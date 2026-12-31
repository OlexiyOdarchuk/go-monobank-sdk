package main

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// next pulls the next event of a key: the way of a program that has no address
// of its own, since a key may register only an address in the public Internet.
func next(t *testing.T, api, key, after string) (body []byte, cursor string, status int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, api+"/relay/v1/events/next", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	if after != "" {
		req.URL.RawQuery = "after=" + after
	}
	req.Header.Set("X-Token", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, err = io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}

	return body, resp.Header.Get("X-Mono-Relay-Cursor"), resp.StatusCode
}

func TestTheProgramSeesOnlyCreditsToTheJar(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	fake := monobanktest.NewServer(t).WithClientInfo(&bank.ClientInfo{
		ID: "owner", Name: "Owner",
		Accounts: bank.Accounts{{AccountID: "card"}},
		Jars:     bank.Jars{{ID: "jar"}, {ID: "other-jar"}},
	})
	client := personal.New("bank-token", fake.Option())
	defer client.Close()
	signer := monobanktest.NewPersonalWebhookSigner(t)
	dir := t.TempDir()
	r, h, err := newRelay(t.Context(), client, signer, "jar",
		"https://relay.example/webhook/secret", filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(t.Context())

	keyFile := filepath.Join(dir, "key")
	if issued, err := issueKey(t.Context(), r, "jar", keyFile); err != nil || !issued {
		t.Fatal(issued, err)
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(raw))
	// A second start issues nothing, though the file is gone.
	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	if issued, err := issueKey(t.Context(), r, "jar", keyFile); err != nil || issued {
		t.Fatal(issued, err)
	}
	// A key without a scope shows that the relay itself has all four events.
	all, err := r.IssueKey(t.Context(), relay.KeyRequest{Name: "all"})
	if err != nil {
		t.Fatal(err)
	}

	api := httptest.NewServer(r.APIHandler())
	defer api.Close()
	// The relay keeps events for a key from its first request on.
	for _, k := range []string{key, all.Key.Reveal()} {
		if _, _, status := next(t, api.URL, k, ""); status != http.StatusNoContent {
			t.Fatal(status)
		}
	}

	sent := map[string][]byte{}
	for _, e := range []struct {
		id, account string
		amount      int64
	}{{"debit", "jar", -500_00}, {"other", "other-jar", 500_00}, {"card", "card", 500_00}, {"donation", "jar", 500_00}} {
		event := &webhook.Response{Type: "StatementItem"}
		event.Data.AccountID = e.account
		tx := &event.Data.Transaction
		tx.ID, tx.Currency, tx.Time.Time = e.id, 980, time.Now()
		tx.Amount.Minor, tx.OperationAmount.Minor, tx.Balance.Minor = e.amount, e.amount, 1500_00
		sent[e.id] = signer.MarshalBody(t, event)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook/secret", sent[e.id]))
		if rec.Code != http.StatusOK {
			t.Fatal(e.id, rec.Code)
		}
	}

	pull := func(k string) (bodies [][]byte) {
		after := ""
		for {
			body, cursor, status := next(t, api.URL, k, after)
			if status != http.StatusOK {
				return bodies
			}
			bodies, after = append(bodies, body), cursor
		}
	}
	if got := pull(all.Key.Reveal()); len(got) != 4 {
		t.Fatalf("the relay has %d events, want 4", len(got))
	}
	if got := pull(key); len(got) != 1 || !bytes.Equal(got[0], sent["donation"]) {
		t.Fatalf("the program got %d events, want the donation as the bank sent it", len(got))
	}

	// What else the key gives.
	program := personal.New(key, monobank.WithBaseURL(api.URL))
	defer program.Close()
	info, err := program.ClientInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != keyName || info.WebHookURL != "" || len(info.Accounts) != 0 || len(info.Jars) != 0 {
		t.Fatal(info)
	}
	if _, err := program.Transactions(t.Context(), "jar", time.Now().Add(-time.Hour), time.Now()); err == nil {
		t.Fatal("the key gave a statement")
	}
	if strings.Contains(logged.String(), key) {
		t.Fatal("the key is in the log")
	}
}

func TestAnExistingKeyFileIsKept(t *testing.T) {
	r, _, err := newRelay(t.Context(), nil, monobanktest.NewPersonalWebhookSigner(t), "jar",
		"https://relay.example/webhook/secret", "")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(t.Context())
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := issueKey(t.Context(), r, "jar", file); err == nil {
		t.Fatal("the file was overwritten")
	}
	if kept, err := os.ReadFile(file); err != nil || string(kept) != "mine" {
		t.Fatal(string(kept), err)
	}
	if keys, err := r.Keys(); err != nil || len(keys) != 0 {
		t.Fatal(keys, err)
	}
}
