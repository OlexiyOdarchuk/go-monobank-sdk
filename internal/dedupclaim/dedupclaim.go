// Package dedupclaim asks a webhook handler's deduper for an event, with a
// time limit, and lets the store calls of one delivery share a limit.
package dedupclaim

import (
	"context"
	"sync/atomic"
	"time"
)

// Timeout is how long the deduper's store has for one call. The bank hangs up
// on a personal webhook after 5 s, 3 of which may go to waits.
const Timeout = 2 * time.Second

// Window is how long after the arrival of a delivery the store calls that
// share a limit may last in any case: the bank's 5 s without one.
const Window = 4 * time.Second

type limitKey struct{}

// limit is what the store calls of one delivery share.
type limit struct {
	arrived time.Time
	used    atomic.Int64 // time inside the calls
	closed  atomic.Bool
}

// left is how long a call that starts now may last.
func (l *limit) left() time.Duration {
	return min(Timeout, max(Window-time.Since(l.arrived), Timeout-time.Duration(l.used.Load())))
}

// Share returns ctx for the store calls, made with [Begin] and [Claim], of a
// delivery that came at arrived. They may last until [Window] after that, or
// until they have used up one [Timeout] together, whichever is later, and
// never longer than Timeout each. So a delivery that came to its stores late
// still has Timeout for them, and slow stores can use all the time there is.
//
// ctx has no deadline: the waits between the calls have limits of their own.
// The zero time and one in the future count as now. A limit that ctx already
// has stays, unless [Close] has ended it.
func Share(ctx context.Context, arrived time.Time) context.Context {
	if l, _ := ctx.Value(limitKey{}).(*limit); l != nil && !l.closed.Load() {
		return ctx
	}

	if now := time.Now(); arrived.IsZero() || arrived.After(now) {
		arrived = now
	}

	return context.WithValue(ctx, limitKey{}, &limit{arrived: arrived})
}

// Close ends the limit of ctx with the delivery it is for: a later [Share] of
// ctx, by somebody who kept it, starts a new one. Calls that were given the
// limit before keep it.
func Close(ctx context.Context) {
	if l, _ := ctx.Value(limitKey{}).(*limit); l != nil {
		l.closed.Store(true)
	}
}

// Begin returns the context of one store call: it ends after what is left of
// the limit that ctx shares, but not before least, or after [Timeout] when ctx
// shares none. Call done once, when the call has returned.
//
// The context itself shares no limit, so a call made inside this one is not
// counted twice.
func Begin(ctx context.Context, least time.Duration) (call context.Context, done func()) {
	l, _ := ctx.Value(limitKey{}).(*limit)
	if l == nil {
		return context.WithTimeout(ctx, Timeout)
	}
	start := time.Now()
	call, cancel := context.WithTimeout(context.WithValue(ctx, limitKey{}, (*limit)(nil)), max(l.left(), least))

	return call, func() {
		cancel()
		l.used.Add(int64(time.Since(start)))
	}
}

// Store is the part of a token deduper with the claim states S that Claim
// needs.
type Store[S any] interface {
	Claim(ctx context.Context, key string) (state S, token string, err error)
	Release(ctx context.Context, key, token string) error
}

// Claim is d.Claim on a context that keeps the values of ctx but not its end,
// and ends after [Timeout], or what [Share] leaves it. A Claim that failed
// may still have taken the key. When it gave its token with the error, Claim
// releases the key, with a [Timeout] of its own; without one a release could
// drop somebody else's claim. An error of that release says nothing new,
// since the key may not be held at all.
func Claim[S any](ctx context.Context, d Store[S], key string) (state S, token string, err error) {
	state, token, err = claim(ctx, d, key)
	if err != nil && token != "" {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), Timeout)
		defer cancel()
		_ = d.Release(ctx, key, token)
	}

	return state, token, err
}

func claim[S any](ctx context.Context, d Store[S], key string) (state S, token string, err error) {
	ctx, done := Begin(context.WithoutCancel(ctx), 0)
	defer done()

	return d.Claim(ctx, key)
}
