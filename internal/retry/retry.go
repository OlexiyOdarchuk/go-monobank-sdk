// Package retry repeats a request after a temporary failure: the number of
// attempts, the pauses between them and the server's hint for a pause. The
// root client, installment and jar use it, so that they load the bank alike
// and there is one copy of the rules. Which answer is worth
// another attempt says [Temporary]. Which request may be repeated is for the
// client to decide: it returns a [Transient] for a failure that is retried.
package retry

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

// NoHint is the sentinel value of ParseHint meaning
// "header missing or unparseable". It distinguishes this case from a
// real "Retry-After: 0" (retry immediately).
const NoHint = time.Duration(-1)

// Policy controls automatic retries on transient HTTP failures.
//
// A client starts from [Default] and its WithRetry option changes it with
// [Policy.With]. The zero value sends the request once.
type Policy struct {
	MaxAttempts int           // total attempts including the first; 0 or 1 means no retry
	BaseDelay   time.Duration // initial backoff
	MaxDelay    time.Duration // upper bound for any single sleep

	// Sleep waits between attempts; nil means the function Sleep. Tests replace
	// it to see the pauses without waiting for them.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Temporary reports whether an answer with status may pass by itself, so that
// a request that is safe to repeat is worth another attempt: the limit, and
// every 5xx but 501 and 505. Those two say that the server does not support
// the request, and it would say so again.
func Temporary(status int) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusNotImplemented, http.StatusHTTPVersionNotSupported:
		return false
	default:
		return status >= 500 && status <= 599
	}
}

// Sleep waits for d or until ctx ends, whichever comes first.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Default is the policy of a client built without its WithRetry option, and
// what [Policy.With] falls back to. Retries are on by default because a brief
// 5xx or 429 on a read is the commonest failure, and a default that needs
// opting in is easy to miss. The numbers are those of monobank-rs, so the
// two SDKs load the bank alike; change them together.
var Default = Policy{
	MaxAttempts: 3,
	BaseDelay:   500 * time.Millisecond,
	MaxDelay:    30 * time.Second,
}

// With returns rp changed as the WithRetry options document it: 0 attempts
// give the [Default] whatever the delays, and a delay that is not positive
// keeps the one of rp, else of the Default.
func (rp Policy) With(attempts int, baseDelay, maxDelay time.Duration) Policy {
	if attempts == 0 {
		return Default
	}
	rp.MaxAttempts = attempts
	if baseDelay > 0 {
		rp.BaseDelay = baseDelay
	} else if rp.BaseDelay == 0 {
		rp.BaseDelay = Default.BaseDelay
	}
	if maxDelay > 0 {
		rp.MaxDelay = maxDelay
	} else if rp.MaxDelay == 0 {
		rp.MaxDelay = Default.MaxDelay
	}

	return rp
}

// Run executes fn until it succeeds, the policy's attempt budget is
// exhausted, or fn returns a non-retryable error.
//
// A retry that is given up while waiting for it (ctx ends during the
// pause, the pause would last until the deadline of ctx or longer, the
// rate limiter fails) returns the reason together with the failure it was
// to retry: with the reason alone the caller would not learn what the
// bank answered. A pause that cannot end before the deadline is not
// begun, since waiting would only delay the same error.
//
// A [Transient] is a word between fn and Run: what Run returns holds its
// Cause.
func (rp Policy) Run(ctx context.Context, fn func() error) error {
	attempts := rp.MaxAttempts
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error // of the attempt before, without its Transient
	for i := 0; i < attempts; i++ {
		err := fn()
		if err == nil {
			return nil
		}
		var limited *Final
		if errors.As(err, &limited) {
			doing := "waiting"
			if limited.preparing {
				doing = "preparing"
			}

			return givenUp(limited.Err, doing, lastErr)
		}
		ts, ok := err.(*Transient) //nolint:errorlint // fn returns it unwrapped
		if !ok {
			return err
		}
		lastErr = ts.Cause
		if i == attempts-1 {
			break
		}

		var delay time.Duration
		switch {
		case ts.RetryAfter > 0:
			// Retrying sooner than the server asked only earns the same
			// answer and spends the attempts; the caller gets the wait in
			// the APIError instead.
			if rp.MaxDelay > 0 && ts.RetryAfter > rp.MaxDelay {
				return lastErr
			}
			delay = ts.RetryAfter
		case ts.RetryAfter == 0:
			// "Retry-After: 0" or a past date; MinPause below keeps
			// a server that says so on every 503 from getting
			// back-to-back requests.
			delay = 0
		default: // NoHint — header absent
			delay = Backoff(rp.BaseDelay, rp.MaxDelay, i)
		}
		delay = max(delay, MinPause)
		if delay > rp.MaxDelay && rp.MaxDelay > 0 {
			delay = rp.MaxDelay
		}

		// First, because a cancelled context may have a deadline too, and
		// the caller has to see which of the two ended the call.
		if err := ctx.Err(); err != nil {
			return givenUp(err, "waiting", lastErr)
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return givenUp(retrywait.ErrPastDeadline, "waiting", lastErr)
		}

		sleep := rp.Sleep
		if sleep == nil {
			sleep = Sleep
		}
		if err := sleep(ctx, delay); err != nil {
			return givenUp(err, "waiting", lastErr)
		}
	}
	return lastErr
}

// givenUp is the error of a call that ends before its next attempt, while
// doing. lastErr is the failure of the attempt before, nil if there was none.
func givenUp(reason error, doing string, lastErr error) error {
	if lastErr == nil {
		return reason
	}

	return fmt.Errorf("%w while %s to retry: %w", reason, doing, lastErr)
}

// Final marks a failure that ends the call whatever the attempts left, one of
// the client's rate limiter for example, so that [Policy.Run] can tell it from
// the outcome of an attempt. It never leaves Run.
type Final struct {
	Err       error
	preparing bool
}

func (e *Final) Error() string { return e.Err.Error() }

// NotPrepared is the [Final] of an attempt that could not be made ready to
// send. An err that has a Final inside stays as it is.
func NotPrepared(err error) error {
	if _, ok := errors.AsType[*Final](err); ok {
		return err
	}

	return &Final{Err: err, preparing: true}
}

// MinPause is the shortest pause between two attempts, whatever the
// server's hint says, and the smallest delay [Backoff] returns when the
// policy has a base delay. Without a floor, full or equal jitter at very
// small bases can produce 0ns delays, and a 5xx storm would translate into
// an instant-retry storm against the bank.
const MinPause = 50 * time.Millisecond

// Backoff returns the delay for attempt n (0-indexed) using
// exponential growth with EQUAL jitter (d/2 + rand(d/2)), clamped
// at ceiling. The d/2 floor avoids the full-jitter degenerate case
// where rand.Int64N(d+1) can produce 0 and turn the retry loop
// into a tight spin. Guarded against int64 overflow for large
// attempt values: as soon as the shift would overflow the base,
// returns ceiling.
//
// The parameter is named ceiling rather than max to avoid shadowing
// the Go 1.21 builtin max.
func Backoff(base, ceiling time.Duration, attempt int) time.Duration {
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
	if jitter < MinPause {
		jitter = MinPause
	}
	if ceiling > 0 && jitter > ceiling {
		jitter = ceiling
	}
	return jitter
}

// Transient marks a failure of an attempt that may pass by itself, for
// [Policy.Run] to repeat. RetryAfter is the pause the server asked for, or
// [NoHint]. It never leaves Run.
type Transient struct {
	RetryAfter time.Duration
	Cause      error
}

func (e *Transient) Error() string { return e.Cause.Error() }

func (e *Transient) Unwrap() error { return e.Cause }

// MaxHint caps a server-supplied Retry-After value. Mono
// would never legitimately ask the client to wait days, and an
// adversarial proxy could request hours of backoff to wedge the
// client's connection pool. 24h is generous enough for genuine
// outage windows without letting the header become a DoS vector.
const MaxHint = 24 * time.Hour

// ParseHint parses a Retry-After header value per RFC 7231 §7.1.3.
// If Retry-After is missing or unparseable it falls back to
// X-Rate-Limit-Retry-After-Seconds, which corp-api sends on 429 instead.
// Returns the duration the client should wait. Special cases:
//   - both headers missing or unparseable → [NoHint] (-1)
//   - explicit "0" or HTTP-date in the past → 0 (retry immediately)
//   - any positive value → that value, clamped to [MaxHint]
//
// A date is measured from the Date of the same answer, however far that is from
// the local clock: one server wrote both, so their difference is right on a
// device whose clock is not set. Only without a Date that can be read is it
// measured from the local clock. (Agreed with monobank-rs.)
//
// Distinguishing "absent" from "0" lets the retry logic apply
// exponential backoff only when the server gave no hint, rather than
// when it said "retry now". The 24-hour ceiling protects against a
// malicious or misconfigured proxy returning a multi-day wait.
func ParseHint(h http.Header) time.Duration { return parseHint(h, time.Now()) }

// parseHint is [ParseHint] at the time now.
func parseHint(h http.Header, now time.Time) time.Duration {
	if date, err := http.ParseTime(h.Get("Date")); err == nil {
		now = date
	}
	if d := parseRetryHint(h.Get("Retry-After"), now); d != NoHint {
		return d
	}

	return parseRetryHint(h.Get("X-Rate-Limit-Retry-After-Seconds"), now)
}

// parseRetryHint parses the value of one header for [ParseHint]. now is the
// time that a date is measured from.
func parseRetryHint(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return NoHint
	}
	secs, err := strconv.Atoi(v)
	if err == nil && secs >= 0 {
		// Clamp in seconds, before the multiply. time.Duration(secs) *
		// time.Second overflows int64 past ~9.2e9 seconds and wraps
		// negative, which a post-multiply ceiling check silently misses:
		// the wrapped value then reads as NoHint and the server's
		// hint is dropped instead of being capped.
		if secs > int(MaxHint/time.Second) {
			return MaxHint
		}
		return time.Duration(secs) * time.Second
	}
	// Atoi returns ErrRange as soon as the value overflows, without
	// reading the rest of the string, so the digits are checked here.
	if errors.Is(err, strconv.ErrRange) && strings.Trim(strings.TrimPrefix(v, "+"), "0123456789") == "" {
		return MaxHint
	}
	if t, err := http.ParseTime(v); err == nil {
		// Sub gives the longest duration there is for a longer difference.
		if d := t.Sub(now); d > 0 {
			if d > MaxHint {
				d = MaxHint
			}
			return d
		}
		return 0 // past date → retry immediately
	}
	return NoHint
}
