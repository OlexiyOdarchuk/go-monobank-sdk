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
unknown; the error says that it may have been done. Unwrap the `*monobank.APIError` with the standard errors package.
For a business payment generate a key with `business.NewIdempotencyKey` once,
store it with the logical payment and pass it to `business.Client.PreparePayment`.
Reuse that key only for the same operation. Reconcile with
`business.Client.PaymentStateByReference` when an external reference is available.
