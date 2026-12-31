# Payments and verified deliveries

For a checkout store the order with its expected amount and currency, and a new `Reference`
for every payment attempt, such as `order-42-1`. Create an invoice with
`acquiring.Client.CreateInvoice`, save the invoice ID and direct the buyer to PageURL. A
hold still needs capture with `acquiring.Client.FinalizeInvoice`, which needs the amount too.
Before fulfillment check the verified event or `acquiring.Client.InvoiceStatus` against the
saved order: the invoice ID that `acquiring.Client.CreateInvoice` returned, the amount and the
currency. An equal `Reference` is not enough. Events may arrive out of order: the one with the
larger `modifiedDate` is current. Compare `modifiedDate` with what you stored, and never let an
event with an older `modifiedDate` overwrite a newer state. An invoice in EUR or USD may come
back in UAH: monobank is reported to settle it in hryvnias (its developer chat, noted
2026-12-17; the specs do not say it), so its amount and currency may differ from the order
without an error.

Acquiring payments and refunds with an unknown outcome:

The client sends the calls that charge, refund, capture, create or close an invoice once,
whatever the retry options. Only a retry layer of your own (a round tripper,
`monobank.WithHTTPDoer`, a proxy) can repeat one. If you have such a layer, any error after
sending means unknown, and neither a 4xx, a `failure` answer nor a `failure` entry closes an
attempt: go to rule 4.

1. One open attempt. Before a new charge for an order, every earlier invoice whose ID you
   know must be closed: `failure`, `expired`, `reversed` with the whole amount returned (add
   up the `success` entries of `CancelList`), or invalidated with
   `acquiring.Client.RemoveInvoice` and then not `processing`, `hold` or `success`. One in
   `created` can still be paid. The docs do not say this about `failure`, so call
   `acquiring.Client.RemoveInvoice` for it too if the buyer has its page, then check the
   status again.
2. A lost response (no answer, 408, 5xx) means unknown, not failed:
   `monobank.MayHaveBeenDone` is true for its error. The exception is
   an error for which `monobank.NotSent` is true: the request certainly did not reach the
   bank, and the attempt is closed. Give every attempt
   a new `Reference`, stored with the order before sending. Look at all rows with that
   `Reference` in `acquiring.Client.Statement`, from before the first attempt until now,
   with the `code` the invoice was created with; for a QR cash desk read
   `acquiring.Client.QRDetails` first, or a payment made between the two reads shows in
   neither. `success` proves a payment if the row has the amount and the currency of the
   attempt too, and its invoice ID when you know it. `hold` and `processing` are followed by
   invoice ID, `failure` closes the attempt only if its `Reference` was sent once. Nothing
   found, or a failed read, is still unknown: do not charge again, look later, then rule 4.
3. Refunds. Give every attempt of a refund its own new `ExtRef`, stored before sending
   together with your own ID of that refund. Look up all its attempts in `CancelList` of
   `acquiring.Client.InvoiceStatus`. A `success` entry for any of them: the refund is done,
   send nothing more for it. `processing`: wait. Send a new attempt only when every earlier
   one has failed: by its own answer (status `failure`, or a 4xx other than 408), or
   by a `failure` entry with its `ExtRef`, if that `ExtRef` was sent once. The bank
   documents no deduplication by `ExtRef`. An attempt in `processing`, or one that none of
   this explains, blocks every new refund of that invoice, partial ones included: look
   later; if it stays unknown, rule 4.
4. Way out. A person checks an attempt that stays unknown in the merchant cabinet or with
   the bank's support. Record the answer: the attempt then counts as done or failed.
   Exception: after a lost `acquiring.Client.CreateInvoice` without `QrID` you can create a
   new invoice, since the buyer never got the lost `PageURL`. This does not apply to
   `acquiring.Client.PaymentDirect`, `acquiring.Client.WalletPayment` or
   `acquiring.Client.SyncPayment`: they charge at once.

Also:

- In `acquiring.Client.Statement` no status shows a refund: refunds are only in the row's
  `CancelList`, so check it before shipping.
- `acquiring.Client.Statement` can return rows together with an error: a row that cannot
  be read was left out, so do not treat the statement as complete. An error of a write
  that says the operation may have been done is a lost response.
- An invoice on a QR cash desk is yours if `acquiring.Client.InvoiceStatus` shows your
  `Reference`, amount and currency; do not reset the amount of another one. The docs do not say that
  `acquiring.Client.QRResetAmount` makes an invoice unpayable, so close it too (rule 1).
  After `ORDER_IN_PROGRESS` create no other invoice and follow that invoice ID.
- In the response of `acquiring.Client.PaymentDirect` or `acquiring.Client.WalletPayment`
  `success` and `failure` are final. Send the buyer to `TDSUrl` only when the status is
  `processing` and `TDSUrl` is not empty. Otherwise, while the status is not final, use
  `acquiring.Client.PollInvoice`.
- `acquiring.Client.SyncPayment` has no webhook address. Read the status in its response,
  then use `acquiring.Client.PollInvoice` while it is not final. Only `success` is a
  payment; polling stops at `hold` only with `TreatHoldAsTerminal`.
- `acquiring.ClassifyChargeWithPaid` does not see a cancellation: check the subscription's
  status first. With no charges listed, try an earlier `DateFrom`, then pass `""` as the
  charge status. `Summary.TotalPaid` counts every charge ever made, so it does not show
  that the current period is paid.
- After a cancellation count access from the latest successful charge. Read every page with
  `acquiring.Client.SubscriptionPaymentsAll` and compare `ChargedAt`: the docs do not state
  the order. A refunded charge no longer pays for its period.
- On `acquiring.HealthWalletDead` cancel the subscription first, then ask the customer for
  a new one.

For the monopay button, sign the order on the server with `acquiring.SignMonoPayOrder`
and read the key with `acquiring.ParseMonoPayPrivateKey`. Take the amount and items from
the saved order, not from the browser, and use a new request ID for every order. The buyer
can read the whole payload.

| Delivery | Entry point | Verification material |
| --- | --- | --- |
| Personal statement | `webhook.NewHandler` | Bank key from `bank.New` |
| Corporate webhook event | `corporate.NewBankRequestHandler` | Bank key and original request |
| monoKEP callback | `corporate.NewSignatureCallbackHandler` | None: only an unverified request ID, read the state with `SignatureStatus` |
| Acquiring invoice | `acquiring.NewWebhookHandler` | Merchant public key from the acquiring client |
| Business payment | `business.NewWebhookHandler` | Signing secret and the application's access tokens |
| Installment callback | `installment.NewCallbackHandler` | Store secret |

Only a verified signature shows that a payment happened. Set `OnUnparsed` in the personal
and the acquiring handler: it gets a signed event that cannot be read or lacks its id,
status, amount or currency (in acquiring also the status of a refund). Without it the personal
handler answers 200 and the acquiring one 400, and only `OnError` hears of the event.
`OnPayment` in `webhook.Options` gets the final state of a payment created without a callback
URL.

In an installment callback, read the state with `installment.Client.OrderState` and match the
order. Hand over the goods of an ordinary order at `IN_PROCESS/WAITING_FOR_STORE_CONFIRM`, then
call `installment.Client.ConfirmOrder`; those of a QR cart at `SUCCESS/ACTIVE`. `SUCCESS` alone is
also a returned order: `installment.OrderStateInfo.IsPaid` is true only with `ACTIVE` or `DONE`.

The handlers check the form of the signature header first, then read the body: a request
without it gets 401, and an answer given before the body is read closes the connection.
Verify the original bytes before trusting any fields. Re-encoding JSON can change
the signed bytes. Keep the personal callback path secret and restrict accepted
accounts. The personal bank request can time out after five seconds and return after
60 and 600 seconds. If the third attempt fails too, monobank switches the personal
webhook off. Bank support (2026-12-30) confirmed that it then has to be registered again,
with `personal.Client.SetWebHook`, to receive later transactions.
Persist work promptly. The personal, corporate, acquiring, business and installment handlers skip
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
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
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
			// The invoice ID CreateInvoice returned, and the amount and the
			// currency of the order. An equal reference is not enough.
			if inv.InvoiceID != "demo" || inv.Amount.Minor != 4200 || inv.Currency != 980 ||
				inv.Status != acquiring.InvoiceSuccess {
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
		Amount: money.Money{Minor: 4200, Code: 980}, Currency: 980,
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

To test a receiver of personal or corporate webhooks, sign the body with
`monobanktest.NewPersonalWebhookSigner`: give the signer to the handler as its `Keys` and
pass the result of `monobanktest.PersonalWebhookSigner.Request` to `ServeHTTP`.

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
- One request per key at a time: on `409 PULL_IN_PROGRESS` wait for `Retry-After`. After a
  client disconnects, its turn is free as soon as the relay's server notices, at the latest at
  the end of the wait. Give the
  HTTP client a timeout longer than `wait`.
- The relay keeps the events in memory, at most 1024 per key and `MaxPullBytes` over all
  keys, and drops them after 24 hours without a request. Drops go to its `OnError`.

When the owner of a jar does not want to give a program the bank token, the owner runs the
relay and issues a key limited to credits to that jar. The program sees those events as the
bank sent them: the amount, the comment, often the payer's name, and the balance of the jar.
With the key client-info has only the key's id and name and its webhook: no accounts, no
statement. The SDK's `examples/relay-charity` has both sides.

<!-- example: relay_key -->
```go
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
```

Business (corp-api) payment webhooks need two addresses. `business.NewTokenHandler` serves
the token endpoint: it checks the login and the token secret the bank sends and issues an
access token for 10 minutes. `business.NewWebhookHandler` receives the events; set its
`Tokens` to `business.TokenHandler.Tokens` of the first handler. The tokens are computed
from the token secret and not stored, so instances with the same secret accept each other's
tokens, also after a restart. The token secret has to be at least 32 bytes long. The bank
calls the token endpoint while `business.Client.SaveWebhook` runs, so the order is: serve
both handlers, then call `business.Client.SaveWebhook` with the same login and secrets.

To replace the token secret, first list the new pair beside the old one in `Credentials` of
every instance. If the signing secret changes too, list the new one beside the old one in
`SigningSecrets`. Wait until no delivery waits for a repeat: for 30 minutes after that
rollout no instance was down, and every delivery was answered within 15 s and not with a
3xx, 408, 429 or 5xx. Then call `business.Client.SaveWebhook` with the new values, and with
the current signing secret if it stays. On an error keep the old values and call it again; wait
until SaveWebhook succeeds. Wait at least 30 minutes more, then remove the old pair and the old
signing secret. Last, compare the statement with the payments received since before the change.
The old pair does not extend an issued token, which is refused after at most 12 minutes, and a
repeat answered 401 does not come again; the bank may still ask for a token with the old pair.
The 30 minutes are a margin: five attempts 4 to 5 minutes apart take 16 to 20 minutes, and the
spec guarantees neither number. The docs do not say whether a repeat carries a new token. For a
leaked secret skip both waits: call `business.Client.SaveWebhook` as soon as every instance has
the new values, remove the old ones as soon as it succeeds, and rely on the statement.

An application with its own token endpoint returns from `Tokens` every access token it
issued that has not expired.

Stop a server that receives webhooks on SIGTERM with the HTTP server's `Shutdown` and
then the handler's `WaitForHandlers`, with one context for both that lasts 15 s longer
than `EventTimeout` (30 s by default): over HTTP/2 `Shutdown` does not wait for an event whose
connection the bank has closed. With a relay call its `Shutdown` before both, with a timeout
of its own. After the first signal call the `stop` function that
signal.NotifyContext returned, so that a second one ends the process at once. The
container's grace period has to be longer than the sum of the timeouts. The defaults are
too short: Docker gives 10 s (`docker stop --timeout`, `stop_grace_period`), Kubernetes 30 s
(`terminationGracePeriodSeconds`).

In the statement `amount` is an integer in kopiykas with a sign. In the webhook it is a
decimal in hryvnias, and the event's `Type` tells the direction: convert with
`business.WebhookPayment.AmountMoney`, never a float. Count money as received only for an
incoming payment with status `DONE` that is not a reversal.

Delivery is at least once. The default deduper is in memory and a restart clears it, so make
the work for an event safe to run twice and set a deduper that lasts in production; with
several instances use `DedupClaim` or `DedupToken`. The bank waits 15 seconds for the answer:
queue the work and return. It repeats a delivery only after a timeout, a connection error, a
3xx, 408, 429 or 5xx; any other 4xx is final. Bank support (2026-12-24) says it makes up to
five attempts, 4 minutes apart; the spec guarantees neither. A signed event the SDK cannot read
goes to `OnUnparsed` with its body: store it, because the bank does not repeat it after a 200.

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
