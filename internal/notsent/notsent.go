// Package notsent tells a caller that a call ended before its request was
// given to the transport, so that nothing of it can have reached the
// server.
//
// An error of a write leaves open whether the server acted on it. The
// caller that has to know, as webhook/relay does when it changes the
// bank's webhook, cannot tell from the error alone: a context that ended
// in the client's rate limiter and one that ended while the answer was
// awaited give the same error. The client knows which it was. It says so
// through the request's context, as package noretry does. A caller of the SDK
// has the simpler [IsNotSent], for which [Call] marks the error: it knows of
// one call and gives no reason.
//
// A report belongs to the error it was made with. The tracked call may
// return another one, from a request that a client of the user's made by
// itself, and the report says nothing about that.
//
// No report of a [Tracker] counts once the transport was called, not even for
// a failed DNS lookup or a refused connection: that costs the caller one more
// call, a wrong "not sent" gives it a wrong answer. monobank-rs draws the line
// in the same place.
//
// The counterpart, [IsOpen], tells the errors of a call that may have been done:
// see [Openf]. It is here so that the two cannot both be true.
//
// The tracker also keeps what a 4xx cannot say of the attempts before it:
// a call that is retried may take effect on one attempt and be refused on
// the next. [Unsettled] marks such an attempt. It is a fact of the whole
// call, so it is not tied to an error as a report is.
package notsent

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync/atomic"
)

// key is the context key of the tracker.
type key struct{}

// Tracker collects what the calls made with its context report. It is safe
// for concurrent use.
type Tracker struct {
	reached   atomic.Bool
	unsettled atomic.Bool
	// pending is what [Attempted] said of the last attempt, earlier whether it
	// was true of one before.
	pending, earlier, cut atomic.Bool
	last                  atomic.Pointer[report] // nil until something is reported
}

// report is one call that ended with err.
type report struct {
	err error
	why string
}

// Track returns a copy of ctx with a new tracker. Use it for one call: the
// transport reached by any call with the context counts for all of them.
func Track(ctx context.Context) (context.Context, *Tracker) {
	t := &Tracker{}

	return context.WithValue(ctx, key{}, t), t
}

// Untrack returns a copy of ctx without the tracker, for code of the caller's
// that may use it for a call of its own.
func Untrack(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, (*Tracker)(nil))
}

// Tracked reports whether ctx has a tracker.
func Tracked(ctx context.Context) bool { return from(ctx) != nil }

// from returns the tracker of ctx, nil if there is none. A nil ctx is
// allowed, because the checks that report come before anything uses it.
func from(ctx context.Context) *Tracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(key{}).(*Tracker)

	return t
}

// Report says that a call is about to return err. It counts as "not sent"
// only if the transport was never reached with this context, so a call may
// report every error it returns, without keeping track of its attempts.
//
// why is shown to the user in place of the error's text where that may
// hold a URL, so it must hold no value of the caller's.
func Report(ctx context.Context, err error, why string) {
	if t := from(ctx); t != nil {
		t.last.Store(&report{err: err, why: why})
	}
}

// Reached says that the transport is about to be called. No report, before
// or after it, counts any more.
func Reached(ctx context.Context) {
	if t := from(ctx); t != nil {
		t.reached.Store(true)
	}
}

// Refusal reports whether an answer with status says that the server did
// not do what was asked: a 4xx but 408 and 429. Those two are the ones a
// client is expected to repeat, and the bank's spec does not say that the
// request had no effect.
func Refusal(status int) bool {
	return status >= 400 && status < 500 &&
		status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// Unsettled says that an attempt to change something had a connection and
// ended without a [Refusal], so it may have taken effect. A later refusal does
// not undo it.
func Unsettled(ctx context.Context) {
	if t := from(ctx); t != nil {
		t.unsettled.Store(true)
	}
}

// Unsettled reports whether any attempt of the tracked call may have taken
// effect. false says nothing of attempts that nobody told the tracker of.
func (t *Tracker) Unsettled() bool { return t.unsettled.Load() }

// Attempted says how an attempt to change something ended: whether it may
// have been carried out. That is so after an answer that was lost or broke
// off, a 408, a 5xx and a success; not after another 4xx, 429 included, nor
// without a connection.
func Attempted(ctx context.Context, mayBeDone bool) {
	if t := from(ctx); t != nil {
		t.cut.Store(false)
		if t.pending.Swap(mayBeDone) {
			t.earlier.Store(true)
		}
	}
}

// EarlierMayBeDone reports whether an attempt before the last one may have
// been carried out.
func (t *Tracker) EarlierMayBeDone() bool { return t.earlier.Load() }

// CutErrorBody says that the body of the last answer, an error, did not
// arrive whole.
func CutErrorBody(ctx context.Context) {
	if t := from(ctx); t != nil {
		t.cut.Store(true)
	}
}

// ErrorBodyCut reports what [CutErrorBody] said of the last attempt.
func (t *Tracker) ErrorBodyCut() bool { return t.cut.Load() }

// NotSent reports whether err, which the tracked call returned, is or wraps
// the error reported last, and the transport was never reached; why is the
// reason given with it. Without a report nothing is known, so ok is false.
//
// Two errors that are the same value, such as [context.DeadlineExceeded]
// of two calls, cannot be told apart.
func (t *Tracker) NotSent(err error) (why string, ok bool) {
	r := t.last.Load()
	if r == nil || t.reached.Load() || !holds(err, r.err) {
		return "", false
	}

	return r.why, true
}

// holds reports whether err is reported, or wraps it with nothing beside
// it. [errors.Is] says yes too often here: it looks into a join, where the
// other error may be of a request that was sent, and asks the Is methods,
// which compare kinds of errors and not calls. It also panics on a value
// whose type can be compared and whose contents cannot.
func holds(err, reported error) bool {
	if !reflect.ValueOf(reported).Comparable() {
		return false
	}
	for ; err != nil; err = errors.Unwrap(err) {
		if err == reported { //nolint:errorlint // identity is the point
			return true
		}
	}

	return false
}
