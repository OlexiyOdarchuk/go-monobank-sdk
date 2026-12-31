package site_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// region: statement
// received adds up the hryvnias that came to a company account in a period.
func received(ctx context.Context, client *business.Client, iban string, from, to time.Time) (money.Money, error) {
	total := money.New(0, currency.UAH)
	for op, err := range client.StatementAll(ctx, iban, from, to, 0) {
		if err != nil {
			return total, err // the total is not complete
		}
		if op.Status != business.OperationDone || op.Reverse || op.Amount.Minor <= 0 {
			continue // not finished, returned, or money that left
		}
		if total, err = total.Add(op.Amount); err != nil {
			return total, err
		}
	}
	return total, nil
}

// endregion

// region: payment
// preparePayment gives the bank a payment for a person to sign. Store key and
// in.ExternalReference before the first call, and use the same two to repeat it.
func preparePayment(ctx context.Context, client *business.Client, key string, in *business.PaymentRequest) (string, error) {
	made, err := client.PreparePayment(ctx, key, in)
	if err == nil {
		return made.ID, nil
	}
	if monobank.MayHaveBeenDone(err) {
		// The answer was lost. Look for the payment before anything else.
		if found, lookErr := client.PaymentStateByReference(ctx, in.ExternalReference); lookErr == nil {
			return found.ID, nil
		}
	}
	return "", err
}

// endregion

// region: webhook
// newBusinessHandlers makes the two addresses the bank calls: the first gives
// it an access token, the second receives the payments.
func newBusinessHandlers(login, tokenSecret, signingSecret string,
	paid func(ctx context.Context, id string, amount money.Money) error, report func(error),
) (tokens *business.TokenHandler, hook *business.WebhookHandler, err error) {
	tokens, err = business.NewTokenHandler(business.TokenHandlerOptions{
		Credentials: []business.TokenCredentials{{Login: login, TokenSecret: tokenSecret}},
		OnError:     report,
	})
	if err != nil {
		return nil, nil, err
	}
	hook, err = business.NewWebhookHandler(business.WebhookHandlerOptions{
		SigningSecrets: []string{signingSecret},
		Tokens:         tokens.Tokens,
		OnEvent: func(ctx context.Context, e *business.WebhookEvent) error {
			if e.Type != business.WebhookPaymentIncoming ||
				e.Payment.Status != business.OperationDone || e.Payment.Reverse {
				return nil // the money has not come
			}
			amount, err := e.Payment.AmountMoney()
			if err != nil {
				return err
			}
			return paid(ctx, e.Payment.ID, amount) // store it, then return nil
		},
		OnUnparsed: func(_ context.Context, u *business.UnparsedWebhook) error {
			// Store u.Body for a person to look at: the bank does not send it again.
			report(errors.New(u.Reason))
			return nil
		},
		OnError: report,
	})
	return tokens, hook, err
}

// endregion

func TestBusinessStatement(t *testing.T) {
	s := monobanktest.NewServer(t)
	client := business.New("fake", s.Option())
	defer client.Close()
	s.HandlePrefix("GET", "/ext/v1/statement/", monobanktest.JSON(`[
		{"id":"1","time":1700000100,"amount":100000,"currencyCode":"980","status":"DONE"},
		{"id":"2","time":1700000200,"amount":-5000,"currencyCode":"980","status":"DONE"},
		{"id":"3","time":1700000300,"amount":100,"currencyCode":"980","status":"DONE","reverse":true}]`))
	got, err := received(t.Context(), client, "UA293220010000026000000000001",
		time.Unix(1700000000, 0), time.Unix(1700001000, 0))
	if err != nil || got != money.New(1000_00, currency.UAH) {
		t.Fatal(got, err)
	}
}

func TestBusinessPayment(t *testing.T) {
	s := monobanktest.NewServer(t)
	client := business.New("fake", s.Option(), monobank.WithRetry(1, 0, 0))
	defer client.Close()
	s.Handle("POST", "/ext/v1/payment/prepare", monobanktest.Error(http.StatusBadGateway, "bad gateway"))
	s.Handle("GET", "/ext/v1/payment/state", monobanktest.JSON(`{"id":"p-1","state":"DRAFT"}`))
	key, err := business.NewIdempotencyKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := preparePayment(t.Context(), client, key, &business.PaymentRequest{
		SenderIBAN:  "UA293220010000026000000000001",
		Receiver:    business.PaymentReceiver{IBAN: "UA293220010000026002700000001", EDRPOU: "12345678", Name: "Example LLC"},
		Destination: "Invoice 42", Amount: 1000_00, Currency: "980", ExternalReference: "invoice-42",
	})
	if err != nil || id != "p-1" {
		t.Fatal(id, err)
	}
}

func TestBusinessWebhook(t *testing.T) {
	const login, tokenSecret = "shop", "at-least-32-random-bytes-as-text"
	var paid []string
	tokens, hook, err := newBusinessHandlers(login, tokenSecret, "signing-secret",
		func(_ context.Context, id string, amount money.Money) error {
			paid = append(paid, id+" "+amount.String())
			return nil
		}, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	tokens.ServeHTTP(rec, monobanktest.BusinessTokenRequest(t, "/token", login, tokenSecret))
	var issued struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	signer := monobanktest.NewBusinessWebhookSigner(t, "signing-secret", issued.AccessToken)
	send := func(kind, status string) {
		t.Helper()
		body := []byte(`{"payment":{"id":"p-1","time":1789043696,"amount":1500.00,"currencyCode":"UAH","reverse":false,"status":"` + status + `"}}`)
		if code := deliver(hook, signer.Request(t, "/webhook", kind, body)); code != 200 {
			t.Fatal(code)
		}
	}
	send("payment.incoming", "PENDING")
	send("payment.outgoing", "DONE")
	send("payment.incoming", "DONE")
	send("payment.incoming", "DONE")
	if len(paid) != 1 || paid[0] != "p-1 1500.00 UAH" {
		t.Fatal(paid)
	}
}
