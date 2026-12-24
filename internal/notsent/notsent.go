// Package notsent tells a caller that a call ended before its request was
// given to the transport, so that nothing of it can have reached the
// server.
//
// An error of a write leaves open whether the server acted on it. The
// caller that has to know, as webhook/relay does when it changes the
// bank's webhook, cannot tell from the error alone: a context that ended
// in the client's rate limiter and one that ended while the answer was
// awaited give the same error. The client knows which it was. It says so
// through the request's context, as package noretry does, and not by
// wrapping the error: callers may compare that with ==.
//
// Call [Report] only where this call certainly did not reach the
// transport. Every error after that, a failed DNS lookup or a refused
// connection included, stays unreported: that costs the caller one more
// call, a wrong report gives it a wrong answer. monobank-rs draws the line
// in the same place.
package notsent

import (
	"context"
	"sync/atomic"
)

// key is the context key of the tracker.
type key struct{}

// Tracker collects what the calls made with its context report. It is safe
// for concurrent use.
type Tracker struct {
	reached atomic.Bool
	why     atomic.Pointer[string] // nil until something is reported
}

// Track returns a copy of ctx with a new tracker. Use it for one call: the
// transport reached by any call with the context counts for all of them.
func Track(ctx context.Context) (context.Context, *Tracker) {
	t := &Tracker{}

	return context.WithValue(ctx, key{}, t), t
}

// from returns the tracker of ctx, nil if there is none. A nil ctx is
// allowed, because the checks that report come before anything uses it.
func from(ctx context.Context) *Tracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(key{}).(*Tracker)

	return t
}

// Report says that the call was refused and nothing of it was sent. why is
// shown to the user in place of the error's text where that may hold a
// URL, so it must hold no value of the caller's.
func Report(ctx context.Context, why string) {
	if t := from(ctx); t != nil {
		t.why.Store(&why)
	}
}

// Reached says that the transport is about to be called. No report, before
// or after it, counts any more.
func Reached(ctx context.Context) {
	if t := from(ctx); t != nil {
		t.reached.Store(true)
	}
}

// NotSent reports whether a refusal was reported and the transport was
// never reached. Without a report nothing is known, so it is false.
func (t *Tracker) NotSent() bool { return t.why.Load() != nil && !t.reached.Load() }

// Why is the reason of the last report, "" unless [Tracker.NotSent].
func (t *Tracker) Why() string {
	if !t.NotSent() {
		return ""
	}

	return *t.why.Load()
}
