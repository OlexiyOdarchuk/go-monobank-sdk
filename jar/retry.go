package jar

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retrywait"
)

// This file is a small copy of the retry loop of the root package
// (retry.go), not a use of it. The loop and its policy are unexported
// there, and sharing them would take a new exported name, or an import of
// the whole shared client into a package that has its own on purpose (see
// ARCHITECTURE.md). Keep the two alike: the numbers are those of
// monobank-rs, and a change to one is a change to both. What is left out
// is what jar has no use for: the rate limiter, the X-Rate-Limit header
// of corp-api, and APIError.RetryAfter, which [APIError] does not have.

// retryPolicy controls the automatic retry of transient failures. The
// zero value sends the request once.
type retryPolicy struct {
	maxAttempts int           // total attempts including the first; 0 or 1 means no retry
	baseDelay   time.Duration // initial backoff
	maxDelay    time.Duration // upper bound for any single sleep
}

// defaultRetry is the policy of a client built without [WithRetry], and
// what WithRetry(0, …) falls back to. Retries are on by default because a
// brief 5xx or 429 on a read is the commonest failure, and a default that
// needs opting in is easy to miss.
var defaultRetry = retryPolicy{
	maxAttempts: 3,
	baseDelay:   500 * time.Millisecond,
	maxDelay:    30 * time.Second,
}

// minRetryPause is the shortest pause between two attempts, whatever the
// server's hint says, so that a server that answers every 503 with
// "Retry-After: 0" does not get back-to-back requests.
const minRetryPause = 50 * time.Millisecond

// noRetryAfter is what parseRetryAfter returns for a missing or unreadable
// header, as distinct from a real "Retry-After: 0".
const noRetryAfter = time.Duration(-1)

// maxRetryAfter caps a hint from the server, so that a proxy cannot ask
// for days.
const maxRetryAfter = 24 * time.Hour

// WithRetry changes the automatic retry of a 5xx or 429 answer, which is
// on without this option: 3 attempts in total, the first one included,
// with a base delay of 500 ms and a maximum of 30 s, as in the shared
// client of the SDK ([monobank.WithRetry]). The pause before a retry is
// what the response asks for in Retry-After, or else a random time
// between a half and the whole of baseDelay * 2^(retry-1), capped at
// maxDelay.
//
// WithRetry(1, 0, 0) turns retries off. Do that when something of your
// own already repeats requests, such as the client of [WithHTTPClient]:
// the attempts of the two layers multiply.
//
// attempts counts the first request too. 0 restores all three defaults,
// whatever the delays; a negative number turns retries off, as 1 does. A
// baseDelay or maxDelay that is not positive keeps the value set by an
// earlier WithRetry, else the default.
//
// [Client.ByLongID], a GET, and [Client.ByShortID], a POST, are both
// retried. The bank does not document the endpoint of [Client.ByShortID].
// As far as the SDK has seen it only looks a jar up, so the SDK treats it
// as safe to repeat, and it may be sent more than once, with the same body
// each time. An answer other than a 429 or a 5xx is returned as it is, a
// 404 and a 200 that reports an error among them, and so is a failure of
// the transport (a refused connection, a timeout).
//
// Each attempt has its own timeout (that of [WithHTTPClient], 15 s by
// default), so bound the whole call with a context deadline. Without one,
// a Retry-After of 30 s on every answer means 3 requests and 60 s of
// pauses.
//
// A pause that would last until the context's deadline or longer is not
// slept: the call returns at once, with an error that wraps both
// [context.DeadlineExceeded] and the [*APIError] of the last answer. If the
// context ends while the call waits to retry, the error wraps that error
// and the [*APIError] in the same way.
//
// maxDelay caps every backoff sleep. When the server asks for a wait in
// Retry-After, that wait is slept if it is at most maxDelay; a longer one
// ends the retries and the error of the last answer is returned at once,
// since retrying sooner would only get the same answer. "Retry-After: 0"
// or a past date still waits at least 50 ms. The wait itself is not
// reported: [APIError] has no field for it.
func WithRetry(attempts int, baseDelay, maxDelay time.Duration) Option {
	return func(c *Client) {
		if attempts == 0 {
			c.retry = defaultRetry
			return
		}
		c.retry.maxAttempts = attempts
		if baseDelay > 0 {
			c.retry.baseDelay = baseDelay
		} else if c.retry.baseDelay == 0 {
			c.retry.baseDelay = defaultRetry.baseDelay
		}
		if maxDelay > 0 {
			c.retry.maxDelay = maxDelay
		} else if c.retry.maxDelay == 0 {
			c.retry.maxDelay = defaultRetry.maxDelay
		}
	}
}

// transientError marks the failure of an attempt as one to retry, and
// carries the server's hint. run takes it off before it returns, so the
// caller sees the bank's answer as [decodeAPIError] built it.
type transientError struct {
	err        error
	retryAfter time.Duration // noRetryAfter when the answer had no usable header
}

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

// isTransientStatus reports whether an answer with this status is worth
// asking for again: the limit, and the server's own failures.
func isTransientStatus(code int) bool {
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

// run calls fn until it succeeds, the attempt budget is spent, or fn
// returns an error that is not a [*transientError].
//
// A retry that is given up while waiting for it (the context ends during
// the pause, or the pause would last until its deadline or longer) returns
// the reason together with the answer it was to retry: with the reason
// alone the caller would not learn what the bank said. A pause that cannot
// end before the deadline is not begun, since waiting would only delay the
// same error.
func (rp retryPolicy) run(ctx context.Context, fn func() error) error {
	attempts := max(rp.maxAttempts, 1)

	var lastErr error
	for i := range attempts {
		err := fn()
		var ts *transientError
		if !errors.As(err, &ts) {
			return err
		}
		lastErr = ts.err
		if i == attempts-1 {
			break
		}

		var delay time.Duration
		switch {
		case ts.retryAfter > 0:
			// Retrying sooner than the server asked only earns the same
			// answer and spends the attempts.
			if rp.maxDelay > 0 && ts.retryAfter > rp.maxDelay {
				return lastErr
			}
			delay = ts.retryAfter
		case ts.retryAfter == 0:
			delay = 0
		default: // noRetryAfter: header absent
			delay = backoff(rp.baseDelay, rp.maxDelay, i)
		}
		delay = max(delay, minRetryPause)
		if delay > rp.maxDelay && rp.maxDelay > 0 {
			delay = rp.maxDelay
		}

		// First, because a cancelled context may have a deadline too, and
		// the caller has to see which of the two ended the call.
		if err := ctx.Err(); err != nil {
			return givenUp(err, lastErr)
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return givenUp(retrywait.ErrPastDeadline, lastErr)
		}
		if err := sleepCtx(ctx, delay); err != nil {
			return givenUp(err, lastErr)
		}
	}

	return lastErr
}

// givenUp is the error of a call that ends before its next attempt.
// lastErr is the failure of the attempt before.
func givenUp(reason, lastErr error) error {
	return fmt.Errorf("%w while waiting to retry: %w", reason, lastErr)
}

// sleepCtx waits for d or until ctx ends, whichever comes first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// backoff returns the delay for attempt n (0-indexed): exponential growth
// from base, clamped at ceiling, with equal jitter (half fixed, half
// random). The half that is fixed keeps full jitter from drawing a pause
// of 0 and turning the retries into a tight loop. Guarded against int64
// overflow for large attempt values.
func backoff(base, ceiling time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	var d time.Duration
	const maxShift = 62 // 1 << 62 still fits in int64
	if attempt >= maxShift || base > time.Duration(math.MaxInt64>>attempt) {
		d = ceiling
		if d <= 0 {
			d = base
		}
	} else {
		d = base << attempt
	}
	if ceiling > 0 && d > ceiling {
		d = ceiling
	}
	if d <= 0 {
		return 0
	}
	half := int64(d) / 2
	if half <= 0 {
		half = 1
	}
	//nolint:gosec // G404: backoff jitter does not need crypto-grade randomness.
	jitter := time.Duration(half + rand.Int64N(half))
	if jitter < minRetryPause {
		jitter = minRetryPause
	}
	if ceiling > 0 && jitter > ceiling {
		jitter = ceiling
	}

	return jitter
}

// parseRetryAfter reads a Retry-After header (RFC 9110, 10.2.3) as the
// time to wait. A missing or unreadable one is [noRetryAfter]; "0" and a
// date in the past are 0; anything longer than [maxRetryAfter] is cut to
// it.
func parseRetryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return noRetryAfter
	}
	secs, err := strconv.Atoi(v)
	if err == nil && secs >= 0 {
		// Cut in seconds, before the multiplication: time.Duration(secs) *
		// time.Second wraps negative past about 9.2e9 seconds, and a wrapped
		// value would read as no hint instead of a long one.
		if secs > int(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}

		return time.Duration(secs) * time.Second
	}
	// Atoi stops at the first overflow without reading the rest, so the
	// digits are checked here.
	if errors.Is(err, strconv.ErrRange) && strings.Trim(strings.TrimPrefix(v, "+"), "0123456789") == "" {
		return maxRetryAfter
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return min(d, maxRetryAfter)
		}

		return 0
	}

	return noRetryAfter
}
