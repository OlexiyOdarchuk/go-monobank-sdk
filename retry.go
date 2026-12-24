package monobank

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

// noRetryAfter is the sentinel value of parseRetryAfter meaning
// "header missing or unparseable". It distinguishes this case from a
// real "Retry-After: 0" (retry immediately).
const noRetryAfter = time.Duration(-1)

// retryPolicy controls automatic retries on transient HTTP failures.
//
// [New] starts from defaultRetry; [WithRetry] changes it. The zero value
// sends the request once.
type retryPolicy struct {
	maxAttempts int           // total attempts including the first; 0 or 1 means no retry
	baseDelay   time.Duration // initial backoff
	maxDelay    time.Duration // upper bound for any single sleep

	// sleep waits between attempts; nil means sleepCtx. Tests replace
	// it to see the pauses without waiting for them.
	sleep func(ctx context.Context, d time.Duration) error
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

// minRetryPause is the shortest pause between two attempts, whatever
// the server's hint says.
const minRetryPause = minBackoffFloor

// defaultRetry is the policy of a client built without [WithRetry], and
// what WithRetry falls back to. Retries are on by default because a brief
// 5xx or 429 on a read is the commonest failure, and a default that needs
// opting in is easy to miss. The numbers are those of monobank-rs, so the
// two SDKs load the bank alike; change them together.
var defaultRetry = retryPolicy{
	maxAttempts: 3,
	baseDelay:   500 * time.Millisecond,
	maxDelay:    30 * time.Second,
}

// run executes fn until it succeeds, the policy's attempt budget is
// exhausted, or fn returns a non-retryable error.
//
// A retry that is given up while waiting for it (ctx ends during the
// pause, the pause would last until the deadline of ctx or longer, the
// rate limiter fails) returns the reason together with the failure it was
// to retry: with the reason alone the caller would not learn what the
// bank answered. A pause that cannot end before the deadline is not
// begun, since waiting would only delay the same error.
func (rp retryPolicy) run(ctx context.Context, fn func() error) error {
	attempts := rp.maxAttempts
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for i := 0; i < attempts; i++ {
		err := fn()
		if err == nil {
			return nil
		}
		var limited *limiterError
		if errors.As(err, &limited) {
			return givenUp(limited.err, lastErr)
		}
		lastErr = err
		if i == attempts-1 {
			break
		}

		var ts *transientStatus
		if !errors.As(lastErr, &ts) {
			return lastErr
		}

		var delay time.Duration
		switch {
		case ts.retryAfter > 0:
			// Retrying sooner than the server asked only earns the same
			// answer and spends the attempts; the caller gets the wait in
			// APIError.RetryAfter instead.
			if rp.maxDelay > 0 && ts.retryAfter > rp.maxDelay {
				return lastErr
			}
			delay = ts.retryAfter
		case ts.retryAfter == 0:
			// "Retry-After: 0" or a past date; minRetryPause below keeps
			// a server that says so on every 503 from getting
			// back-to-back requests.
			delay = 0
		default: // noRetryAfter — header absent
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

		sleep := rp.sleep
		if sleep == nil {
			sleep = sleepCtx
		}
		if err := sleep(ctx, delay); err != nil {
			return givenUp(err, lastErr)
		}
	}
	return lastErr
}

// givenUp is the error of a call that ends before its next attempt.
// lastErr is the failure of the attempt before, nil if there was none.
func givenUp(reason, lastErr error) error {
	if lastErr == nil {
		return reason
	}

	return fmt.Errorf("%w while waiting to retry: %w", reason, lastErr)
}

// limiterError marks a failure of the client's [RateLimiter], so that
// [retryPolicy.run] can tell it from the outcome of an attempt. It never
// leaves run.
type limiterError struct{ err error }

func (e *limiterError) Error() string { return e.err.Error() }

// minBackoffFloor is the smallest delay backoff ever returns when
// the policy is enabled (base > 0). Without a floor, full or equal
// jitter at very small bases can produce 0ns delays — a 5xx storm
// would translate into an instant-retry storm against the bank.
const minBackoffFloor = 50 * time.Millisecond

// backoff returns the delay for attempt n (0-indexed) using
// exponential growth with EQUAL jitter (d/2 + rand(d/2)), clamped
// at ceiling. The d/2 floor avoids the full-jitter degenerate case
// where rand.Int64N(d+1) can produce 0 and turn the retry loop
// into a tight spin. Guarded against int64 overflow for large
// attempt values: as soon as the shift would overflow the base,
// returns ceiling.
//
// The parameter is named ceiling rather than max to avoid shadowing
// the Go 1.21 builtin max.
func backoff(base, ceiling time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	// Check overflow BEFORE the shift: if base << attempt would exceed
	// MaxInt64, do not shift at all — return ceiling (or base itself
	// when ceiling is unset).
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
	// Equal jitter — half deterministic, half random. math/rand/v2
	// has no global mutex (PCG per goroutine), safe for high RPS.
	half := int64(d) / 2
	if half <= 0 {
		half = 1
	}
	//nolint:gosec // G404: backoff jitter does not need crypto-grade randomness.
	jitter := time.Duration(half + rand.Int64N(half))
	if jitter < minBackoffFloor {
		jitter = minBackoffFloor
	}
	if ceiling > 0 && jitter > ceiling {
		jitter = ceiling
	}
	return jitter
}

// transientStatus is the error type wrapped around responses that look
// retryable. It carries a Retry-After hint (in nanoseconds) when the server
// supplied one.
type transientStatus struct {
	code       int
	retryAfter time.Duration
	cause      error
}

func (e *transientStatus) Error() string {
	if e.retryAfter > 0 {
		return fmt.Sprintf("transient HTTP %d (retry-after %s): %v", e.code, e.retryAfter, e.cause)
	}
	return fmt.Sprintf("transient HTTP %d: %v", e.code, e.cause)
}

func (e *transientStatus) Unwrap() error { return e.cause }

// maxRetryAfter caps a server-supplied Retry-After value. Mono
// would never legitimately ask the client to wait days, and an
// adversarial proxy could request hours of backoff to wedge the
// client's connection pool. 24h is generous enough for genuine
// outage windows without letting the header become a DoS vector.
const maxRetryAfter = 24 * time.Hour

// parseRetryAfter parses a Retry-After header value per RFC 7231 §7.1.3.
// If Retry-After is missing or unparseable it falls back to
// X-Rate-Limit-Retry-After-Seconds, which corp-api sends on 429 instead.
// Returns the duration the client should wait. Special cases:
//   - both headers missing or unparseable → [noRetryAfter] (-1)
//   - explicit "0" or HTTP-date in the past → 0 (retry immediately)
//   - any positive value → that value, clamped to [maxRetryAfter]
//
// Distinguishing "absent" from "0" lets the retry logic apply
// exponential backoff only when the server gave no hint, rather than
// when it said "retry now". The 24-hour ceiling protects against a
// malicious or misconfigured proxy returning a multi-day wait.
func parseRetryAfter(h http.Header) time.Duration {
	if d := parseRetryHint(h.Get("Retry-After")); d != noRetryAfter {
		return d
	}

	return parseRetryHint(h.Get("X-Rate-Limit-Retry-After-Seconds"))
}

// parseRetryHint parses the value of one header for [parseRetryAfter].
func parseRetryHint(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return noRetryAfter
	}
	secs, err := strconv.Atoi(v)
	if err == nil && secs >= 0 {
		// Clamp in seconds, before the multiply. time.Duration(secs) *
		// time.Second overflows int64 past ~9.2e9 seconds and wraps
		// negative, which a post-multiply ceiling check silently misses:
		// the wrapped value then reads as noRetryAfter and the server's
		// hint is dropped instead of being capped.
		if secs > int(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(secs) * time.Second
	}
	// Atoi returns ErrRange as soon as the value overflows, without
	// reading the rest of the string, so the digits are checked here.
	if errors.Is(err, strconv.ErrRange) && strings.Trim(strings.TrimPrefix(v, "+"), "0123456789") == "" {
		return maxRetryAfter
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			if d > maxRetryAfter {
				d = maxRetryAfter
			}
			return d
		}
		return 0 // past date → retry immediately
	}
	return noRetryAfter
}
