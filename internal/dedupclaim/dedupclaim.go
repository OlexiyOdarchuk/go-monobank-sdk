// Package dedupclaim asks a webhook handler's deduper for an event, with a
// time limit of its own.
package dedupclaim

import (
	"context"
	"time"
)

// Timeout is how long the deduper's store has for one call. The bank hangs up
// on a personal webhook after 5 s, 3 of which may go to waits.
const Timeout = 2 * time.Second

// Store is the part of a token deduper with the claim states S that Claim
// needs.
type Store[S any] interface {
	Claim(ctx context.Context, key string) (state S, token string, err error)
	Release(ctx context.Context, key, token string) error
}

// Claim is d.Claim on a context that keeps the values of ctx but not its end,
// and ends after [Timeout]. A Claim that failed may still have taken the key.
// When it gave its token with the error, Claim releases the key, with the
// same limit; without one a release could drop somebody else's claim. An error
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
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), Timeout)
	defer cancel()

	return d.Claim(ctx, key)
}
