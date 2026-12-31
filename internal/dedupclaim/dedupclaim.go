// Package dedupclaim asks a webhook handler's deduper for an event, with a
// time limit, and lets the store calls of one delivery share that limit.
package dedupclaim

import (
	"context"
	"sync/atomic"
	"time"
)

// Timeout is how long the deduper's store has for one call. The bank hangs up
// on a personal webhook after 5 s, 3 of which may go to waits.
const Timeout = 2 * time.Second

type limitKey struct{}

// limit is the time that the store calls sharing it have used.
type limit struct{ used atomic.Int64 }

// Share returns ctx for store calls that share one [Timeout], those made with
// [Begin] and [Claim]. Only the time inside the calls counts, so ctx has no
// deadline and what comes between the calls takes nothing from them. A limit
// that ctx already has stays.
func Share(ctx context.Context) context.Context {
	if l, _ := ctx.Value(limitKey{}).(*limit); l != nil {
		return ctx
	}

	return context.WithValue(ctx, limitKey{}, new(limit))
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
	left := max(Timeout-time.Duration(l.used.Load()), least)
	start := time.Now()
	call, cancel := context.WithTimeout(context.WithValue(ctx, limitKey{}, (*limit)(nil)), left)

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
// and ends after [Timeout], or what is left of it (see [Share]). A Claim that failed may still have taken the key.
// When it gave its token with the error, Claim releases the key, with a
// [Timeout] of its own; without one a release could drop somebody else's claim. An error
// of that release says nothing new, since the key may not be held at all.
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
