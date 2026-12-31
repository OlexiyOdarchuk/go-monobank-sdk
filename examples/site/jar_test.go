package site_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

// region: collected
// collected tells how much the jar behind a share link has.
func collected(ctx context.Context, client *jar.Client, link string) (money.Money, error) {
	id, err := jar.ParseShareLink(link)
	if err != nil {
		return money.Money{}, err
	}
	info, err := client.ByShortID(ctx, id)
	if err != nil {
		return money.Money{}, err
	}
	if !info.HasJarAmount {
		return money.Money{}, errors.New("the bank did not send the balance")
	}
	return money.New(info.JarAmount, currency.Code(info.Currency)), nil
}

// endregion

// region: ticket
// Ticket is a ticket to a charity event that waits for its donation.
type Ticket struct {
	Code  string // from the comment, such as "k7qf3m9t"
	Price money.Money
	Paid  bool
}

// Desk hands out tickets for donations to one jar.
type Desk struct {
	JarID string // ClientInfo.Jars[i].ID, not the id of the share link

	mu      sync.Mutex
	Tickets map[string]*Ticket // by code; in a real program, a table
}

// payLink is what the participant gets: a page with the amount and the code.
func (d *Desk) payLink(shareID string, t *Ticket) (string, error) {
	return jar.PayLink(shareID, t.Price, t.Code)
}

// onEvent is the OnEvent of webhook.Options.
func (d *Desk) onEvent(_ context.Context, event *webhook.Response) error {
	tx := event.Data.Transaction
	if event.Data.AccountID != d.JarID || tx.Amount.Minor <= 0 {
		return nil // another account, or money that left the jar
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for code, ticket := range d.Tickets {
		if !strings.Contains(strings.ToLower(tx.Comment), code) {
			continue
		}
		if tx.Amount.Minor < ticket.Price.Minor || ticket.Paid {
			break // too little, or paid twice: a person looks at it
		}
		ticket.Paid = true // save it before returning nil
		return nil
	}
	// No ticket fits: keep the donation for a person to look at.
	return nil
}

// endregion

// region: relay-key
// issueJarKey runs on the side of the jar's owner. The program that gets the
// key receives only the money that comes to this jar.
func issueJarKey(ctx context.Context, r *relay.Relay, jarID string) (string, error) {
	issued, err := r.IssueKey(ctx, relay.KeyRequest{
		Name:  "ticket desk",
		Scope: relay.Filter{Accounts: []string{jarID}, Direction: relay.Credit},
	})
	if err != nil {
		return "", err
	}
	return issued.Key.Reveal(), nil // shown once: give it to the program
}

// endregion

func TestJar(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("POST", "/api/handler", monobanktest.JSON(
		`{"name":"Concert","jarAmount":500000,"currency":"980","extJarId":"long","jarStatus":"ACTIVE"}`))
	client, err := jar.New(jar.WithSendBaseURL(s.URL()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := collected(t.Context(), client, "https://send.monobank.ua/jar/ExampleJar01")
	if err != nil || got != money.New(5000_00, currency.UAH) {
		t.Fatal(got, err)
	}
}

func TestDesk(t *testing.T) {
	ticket := &Ticket{Code: "k7qf3m9t", Price: money.New(500_00, currency.UAH)}
	desk := &Desk{JarID: "jar-1", Tickets: map[string]*Ticket{ticket.Code: ticket}}
	link, err := desk.payLink("ExampleJar01", ticket)
	if err != nil || !strings.HasPrefix(link, "https://send.monobank.ua/jar/ExampleJar01?a=500&t=") {
		t.Fatal(link, err)
	}
	signer := monobanktest.NewPersonalWebhookSigner(t)
	h, err := webhook.NewHandler(t.Context(), webhook.Options{Keys: signer, OnEvent: desk.onEvent})
	if err != nil {
		t.Fatal(err)
	}
	send := func(id, account, comment string, amount string) {
		t.Helper()
		body := []byte(`{"type":"StatementItem","data":{"account":"` + account + `","statementItem":{"id":"` + id +
			`","time":` + nowUnix() + `,"amount":` + amount + `,"operationAmount":` + amount +
			`,"currencyCode":980,"comment":"` + comment + `"}}}`)
		if code := deliver(h, signer.Request(t, "POST", "/hook", body)); code != 200 {
			t.Fatal("status", code)
		}
	}
	send("1", "card", "K7QF3M9T", "50000")
	send("2", "jar-1", "k7qf3m9t", "49999")
	send("3", "jar-1", "thanks", "50000")
	if ticket.Paid {
		t.Fatal("the ticket was handed out for a donation that does not fit")
	}
	send("4", "jar-1", "code K7QF3M9T", "50000")
	if !ticket.Paid {
		t.Fatal("the ticket is not paid")
	}
}

func TestJarKey(t *testing.T) {
	r, err := relay.New(relay.Options{
		Accounts: []string{"jar-1"},
		API:      &relay.APIOptions{IngressURL: "https://hooks.example/webhook/secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Shutdown(t.Context())
	key, err := issueJarKey(t.Context(), r, "jar-1")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/relay/v1/whoami", nil)
	req.Header.Set("X-Token", key)
	rec := httptest.NewRecorder()
	r.APIHandler().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"direction":"credit"`) {
		t.Fatal(rec.Code, rec.Body)
	}
}
