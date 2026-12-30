# Payments and verified deliveries

For a checkout store the order reference, expected amount and currency. Create an
invoice with `acquiring.Client.CreateInvoice`, save the invoice ID and direct the
buyer to PageURL. A hold still needs capture with `acquiring.Client.FinalizeInvoice`.
Before fulfillment check the verified event or `acquiring.Client.InvoiceStatus`
against the saved order and payment state. Events may arrive out of order: the one
with the larger `modifiedDate` is current. Compare `modifiedDate` with what you
stored, and never let an event with an older `modifiedDate` overwrite a newer state.

When an acquiring response or webhook is missing:

- A row of `acquiring.Client.Statement` proves a payment only with status `success`; it
  can also be `hold`, `processing` or `failure`. A missing row proves nothing.
- Repeat a refund only with the same `ExtRef`, and only when every attempt with it is
  in `CancelList` and failed. An attempt that is not listed may still be under way.
- After a lost response to an invoice for a QR cash desk, read `acquiring.Client.QRDetails`
  first: the amount may already be on the printed code. Then reset it with
  `acquiring.Client.QRResetAmount` if that invoice is not needed.
- In the response of `acquiring.Client.PaymentDirect` or `acquiring.Client.WalletPayment`
  check for `success` and `failure` before sending the buyer to `TDSUrl`.
- `acquiring.Client.SyncPayment` has no webhook address. Read the status in its response,
  then use `acquiring.Client.PollInvoice` while it is not final.
- For a subscription with no charges listed, check `Summary.TotalPaid` before taking
  access away. After a cancellation count access from the last successful charge.

For the monopay button, sign the order on the server with `acquiring.SignMonoPayOrder`
and read the key with `acquiring.ParseMonoPayPrivateKey`. Take the amount and items from
the saved order, not from the browser, and use a new request ID for every order. The buyer
can read the whole payload.

| Delivery | Entry point | Verification material |
| --- | --- | --- |
| Personal statement | `webhook.NewHandler` | Bank key from `bank.New` |
| Corporate webhook event | `corporate.NewBankRequestHandler` | Bank key and original request |
| Acquiring invoice | `acquiring.NewWebhookHandler` | Merchant public key from the acquiring client |
| Business payment | `business.NewWebhookHandler` | Signing secret and the application's access tokens |
| Installment callback | `installment.NewCallbackHandler` | Store secret |

Verify the original bytes before trusting any fields. Re-encoding JSON can change
the signed bytes. Keep the personal callback path secret and restrict accepted
accounts. The personal bank request can time out after five seconds and return after
60 and 600 seconds. If the third attempt fails too, monobank switches the personal
webhook off. Bank support (2026-12-30) confirmed that it then has to be registered again,
with `personal.Client.SetWebHook`, to receive later transactions.
Persist work promptly. The personal, acquiring, business and installment handlers skip
repeated deliveries by default, with a memory deduper that only covers one process until
eviction or restart. For multiple replicas, use a shared atomic claim and make the business
transition idempotent. Distinct invoice updates can share an ID.

This test signs the same body twice. Both deliveries get a successful response,
and the handler processes the payload once.

<!-- example: webhooks -->
```go
package skill_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestInvoiceDelivery(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	s := monobanktest.NewServer(t).WithAcquiringPubKey(signer)
	c := acquiring.New("fake", s.Option())
	defer c.Close()
	calls := 0
	handler, err := acquiring.NewWebhookHandler(t.Context(), acquiring.WebhookHandlerOptions{
		Keys:  c,
		Dedup: acquiring.NewMemoryDeduper(16),
		OnEvent: func(_ context.Context, inv *acquiring.InvoiceStatusResponse) error {
			if inv.InvoiceID != "demo" || inv.Status != acquiring.InvoiceSuccess {
				t.Error("unexpected invoice")
			}
			calls++
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := signer.MarshalBody(t, acquiring.InvoiceStatusResponse{
		InvoiceID: "demo", Status: acquiring.InvoiceSuccess,
	})
	for range 2 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, signer.Request(t, "POST", "/hook", body))
		if rec.Code != 200 {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("processed %d events", calls)
	}
}
```

One personal webhook can serve several programs through the package `webhook/relay`: its
`New` builds the relay for the `Relay` field of `webhook.Options`. With `APIOptions` the
relay has an HTTP API (`APIHandler`), where programs register their webhooks with a relay
key from `IssueKey`. A program that cannot accept connections pulls its events with its own
relay key instead: `GET /relay/v1/events/next?after=<cursor>&wait=<0..25>`, the key in
`X-Token`.

- `200` is one event as the bank sent it. Verify `X-Sign` over the raw body with the bank's
  key from `bank.New`, as for a webhook. `204` means nothing came within `wait` seconds.
- Send the `X-Mono-Relay-Cursor` of the last processed event as `after`: that acknowledges it.
  Store the cursor only after processing and skip repeats by the event's id.
- The cursor is `<epoch>.<number>`. Another epoch, a gap in the numbers, or a `204` whose
  cursor is above `after` means events may have been dropped: read the statement once.
- One request per key at a time: on `409 PULL_IN_PROGRESS` wait for `Retry-After`. Give the
  HTTP client a timeout longer than `wait`.
- The relay keeps the events in memory, at most 1024 per key and `MaxPullBytes` over all
  keys, and drops them after 24 hours without a request. Drops go to its `OnError`.

Business (corp-api) payment webhooks need two addresses. `business.NewTokenHandler` serves
the token endpoint: it checks the login and the token secret the bank sends and issues an
access token for 10 minutes. `business.NewWebhookHandler` receives the events; set its
`Tokens` to `business.TokenHandler.Tokens` of the first handler. The tokens are computed from
the token secret and not stored, so instances with the same secret accept each other's
tokens, also after a restart. The token secret has to be at least 32 bytes long. The bank
calls the token endpoint while `business.Client.SaveWebhook` runs, so the order is: serve
both handlers, then call `business.Client.SaveWebhook` with the same login and secrets. To
replace the token secret, list the new and the old pair in `Credentials`, call
`business.Client.SaveWebhook`, and remove the old pair 12 minutes later or more. An
application with its own token endpoint returns from `Tokens` every access token it issued
that has not expired.

In the statement `amount` is an integer in kopiykas with a sign. In the webhook it is a
decimal in hryvnias, and the event's `Type` tells the direction: convert with
`business.WebhookPayment.AmountMoney`, never a float. Count money as received only for an
incoming payment with status `DONE` that is not a reversal.

Delivery is at least once. The default deduper is in memory and a restart clears it, so make
the work for an event safe to run twice and set a deduper that lasts in production; with
several instances use `DedupClaim`. The bank waits 15 seconds for the answer: queue the work
and return. It repeats a delivery only after a timeout, a connection error, a 3xx, 408, 429
or 5xx; any other 4xx is final. Bank support (2026-12-24) says it makes up to five attempts,
4 minutes apart; the spec guarantees neither. A signed event the SDK cannot read goes to
`OnUnparsed` with its body: store it, because the bank does not repeat it after a 200.

This test gets a token as the bank does and sends the same payment twice, the second time
under new delivery ids as a retry would. Both deliveries get a successful response, and
`OnEvent` runs once.

<!-- example: business_webhook -->
```go
package skill_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

func TestBusinessPaymentDelivery(t *testing.T) {
	const login, tokenSecret = "client-id", "at-least-32-random-bytes-as-text"
	tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
		Credentials: []business.TokenCredentials{{Login: login, TokenSecret: tokenSecret}},
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	handler, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
		SigningSecrets: []string{"signing-secret"},
		Tokens:         tokens.Tokens,
		OnEvent: func(_ context.Context, e *business.WebhookEvent) error {
			// The webhook amount is a decimal in hryvnias; the statement has
			// kopiykas. AmountMoney converts without a float.
			amount, err := e.Payment.AmountMoney()
			if err != nil {
				return err
			}
			received := e.Type == business.WebhookPaymentIncoming &&
				e.Payment.Status == business.OperationDone && !e.Payment.Reverse
			if !received || amount.Minor != 150000 {
				t.Error("unexpected payment")
			}
			calls++
			return nil
		},
		OnUnparsed: func(_ context.Context, u *business.UnparsedWebhook) error {
			t.Errorf("unreadable event: %s", u.Reason)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// The bank first asks the token endpoint for an access token.
	rec := httptest.NewRecorder()
	tokens.ServeHTTP(rec, monobanktest.BusinessTokenRequest(t, "/token", login, tokenSecret))
	var issued struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil || rec.Code != 200 {
		t.Fatalf("token endpoint: status %d, %v", rec.Code, err)
	}

	signer := monobanktest.NewBusinessWebhookSigner(t, "signing-secret", issued.AccessToken)
	body := []byte(`{"payment":{"id":"payment_123","time":1789043696,` +
		`"amount":1500.00,"currencyCode":"UAH","reverse":false,"status":"DONE"}}`)
	for range 2 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, signer.Request(t, "/webhook", "payment.incoming", body))
		if rec.Code != 200 {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("processed %d events", calls)
	}
}
```
