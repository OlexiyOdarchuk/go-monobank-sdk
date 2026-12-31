# Quotas and uncertain outcomes

Personal client info and statement each allow one request per 60 seconds.
monobank support (December 2026) said statements count per token, not per account,
so share one limiter across accounts.
Range helpers pace requests within one invocation. Coordinate concurrent jobs separately
with `monobank.WithRateLimiter` and `monobank.NewLimiter`. Its calls wait in a queue, in
the order they came. A call whose turn would not come before its context's deadline fails
at once with an error that matches DeadlineExceeded of package context, while the context
itself has not ended: check the error, and pause before calling again. With
`monobank.NewKeyedLimiter`, the personal client uses one bucket for all statements
of a client and one per payment route; the Open Banking account calls use one
per consent; client info and the other calls share the empty key. A key set with `monobank.WithLimiterKey` wins over the route default,
so one keyed limiter used for several tokens needs an explicit key per token.
Call `monobank.KeyedLimiter.Stop` when finished.

Use errors.As to recover the shared API error. Check RetryAfter when present.
The jar and installment packages have their own API errors.

<!-- example: limits -->
```go
package skill_test

import (
	"errors"
	"net/http"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func TestRateLimit(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("GET", "/personal/client-info", monobanktest.Error(429, "slow down"))
	// One attempt: a 429 is retried by default.
	c := personal.New("fake", s.Option(), monobank.WithRetry(1, 0, 0))
	defer c.Close()
	_, err := c.ClientInfo(t.Context())
	var apiErr *monobank.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatal("expected a rate limit response")
	}
}
```

Safe requests are retried by default on 429 and 5xx (but 501 and 505): 3 attempts in total, 500 ms base
delay. After a network failure, an answer that breaks off included, only reads and requests with
an Idempotency-Key are retried, and if there was no answer at all also the deletes of the
business client and the Open Banking calls that revoke a consent or cancel a payment; a request that could not connect was not sent, so any request is, a write
only with the standard transport (an `*http.Transport` that nothing wraps). The
installment client repeats only the calls that read, with the same
numbers (`installment.WithRetry` changes them); calls that
create or change something are sent once. The jar client retries `ByLongID` and
`ByShortID` (a `POST` the SDK treats as a read), with the same numbers and rules; `jar.WithRetry` is
its option. `monobank.WithRetry` changes the numbers; attempts 1 turns retries off, so do
that when another layer already retries.
The default delay cap of 30 seconds
can be shorter than a personal quota window. Budget for both waits and requests.
POST and PATCH normally require an Idempotency-Key for retries. Some calls are
explicitly sent only once, even with `monobank.WithUnsafeRetries`: the calls that move
money or create something that can be paid, Open Banking consents, and a few more whose
godoc says so. The three
business calls with an Idempotency-Key are retried.

A lost answer, a timeout, a 408, a 5xx or an unusable success response leaves a write's outcome
unknown; the error says that it may have been done, and `monobank.MayHaveBeenDone` is true for it,
also when the last answer is a plain refusal and the answer to an earlier attempt was lost. It is false
for a read, for a refusal and whenever `monobank.NotSent` is true. Look for the payment first, then
decide whether to repeat, as the second example does. Ask it of the error the method returned, not of
an API error taken out with errors.As, nor of a copy of its text. Unwrap the `*monobank.APIError` with the standard errors package.
For a business payment generate a key with `business.NewIdempotencyKey` once,
store it with the logical payment and pass it to `business.Client.PreparePayment`.
Reuse that key only for the same operation. Reconcile with
`business.Client.PaymentStateByReference` when an external reference is available:

<!-- example: unknown_outcome -->
```go
package skill_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// prepare makes a payment once. key and in.ExternalReference were stored with it
// before the first call. After an error call it again with the same two.
func prepare(ctx context.Context, c *business.Client, key string, in *business.PaymentRequest) (id string, err error) {
	made, first := c.PreparePayment(ctx, key, in)
	if first == nil {
		return made.ID, nil
	}
	if !monobank.MayHaveBeenDone(first) {
		return "", first // refused or not sent: this call made no payment
	}
	// Look for the payment first, then decide whether to repeat.
	if found, err := c.PaymentStateByReference(ctx, in.ExternalReference); err == nil {
		return found.ID, nil
	}
	// Not found, or not known. The same key makes no second payment; for a call
	// without a key stop here and look again later.
	if made, err = c.PreparePayment(ctx, key, in); err != nil {
		return "", errors.Join(first, err) // the first call is still open, whatever the second says
	}

	return made.ID, nil
}

func TestUnknownOutcome(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("POST", "/ext/v1/payment/prepare", monobanktest.Error(502, "bad gateway"))
	s.Handle("GET", "/ext/v1/payment/state", monobanktest.JSON(`{"id":"p-1","state":"DRAFT"}`))
	c := business.New("fake", s.Option(), monobank.WithRetry(1, 0, 0))
	defer c.Close()
	const key = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	payment := &business.PaymentRequest{
		SenderIBAN:  "UA293220010000026000000000001",
		Receiver:    business.PaymentReceiver{IBAN: "UA293220010000026002700000001", EDRPOU: "12345678", Name: "ТОВ"},
		Destination: "оплата за послуги", Amount: 100_000, Currency: "980", ExternalReference: "order-42",
	}
	id, err := prepare(t.Context(), c, key, payment)
	if err != nil || id != "p-1" {
		t.Fatal(id, err)
	}

	// Nothing is found, and the repeat is refused: the first call is still open.
	statuses := []int{502, 400}
	s.Handle("POST", "/ext/v1/payment/prepare", monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(statuses[0])
		statuses = statuses[1:]
	}))
	s.Handle("GET", "/ext/v1/payment/state", monobanktest.Error(400, "not found"))
	if _, err = prepare(t.Context(), c, key, payment); !monobank.MayHaveBeenDone(err) || len(statuses) != 0 {
		t.Fatal("expected an unknown outcome after both calls:", err)
	}
}
```

