// Package keylock provides per-key mutual exclusion that waits with a
// context and keeps no state for keys nobody holds or waits for.
//
// The webhook handlers use it to run the dedup check, the callback and
// the dedup record for one event as a unit within a process, so two
// concurrent deliveries of the same event do not both run the callback.
// The acquiring, business and installment handlers lock the invoice, the
// payment and the order, so two states of one do not run at once either.
package keylock

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Map is a set of per-key locks. The zero value is ready to use. A Map
// must not be copied after first use.
type Map struct {
	// OnWait, when non-nil, is called when Lock has to wait because
	// the key is held. For tests; set it before the Map is shared.
	OnWait func(key string)
	// OnLock, when non-nil, is called at the start of every Lock. For tests;
	// set it before the Map is shared.
	OnLock func(key string)

	mu sync.Mutex
	m  map[string]*entry
}

type entry struct {
	sem  chan struct{} // capacity 1: holding a token means holding the lock
	refs int           // holders plus waiters; the entry is dropped at 0
}

// Limit is how long after its arrival a webhook delivery may still wait for
// another one of the same event. It is one budget with the wait for the
// bank's key, keycache.RequestWait: the bank hangs up after 5 s, and by then
// the answer has to be there.
const Limit = 3 * time.Second

// ErrLimit is the error of a wait that [Limit] ended.
var ErrLimit = errors.New("it was still being processed 3 s after this one arrived")

// Left is what is left of [Limit] for a delivery that came at arrived. The
// zero time and one in the future count as now.
func Left(arrived time.Time) time.Duration {
	if arrived.IsZero() {
		return Limit
	}

	return Limit - max(time.Since(arrived), 0)
}

// Lock acquires the lock for key, waiting until it is free or ctx
// ends. On success it returns a function that releases the lock; it is
// safe to call more than once and meant to be deferred, so the lock is
// released even if the caller panics.
func (l *Map) Lock(ctx context.Context, key string) (unlock func(), err error) {
	return l.lock(ctx, key, nil)
}

// LockWithin is Lock that also stops waiting after limit, with [ErrLimit].
// With a limit of 0 or less it takes only a free lock.
func (l *Map) LockWithin(ctx context.Context, key string, limit time.Duration) (unlock func(), err error) {
	return l.lock(ctx, key, &limit)
}

func (l *Map) lock(ctx context.Context, key string, limit *time.Duration) (unlock func(), err error) {
	if l.OnLock != nil {
		l.OnLock(key)
	}
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[string]*entry)
	}
	e := l.m[key]
	if e == nil {
		e = &entry{sem: make(chan struct{}, 1)}
		l.m[key] = e
	}
	e.refs++
	l.mu.Unlock()

	select {
	case e.sem <- struct{}{}:
	default:
		if l.OnWait != nil {
			l.OnWait(key)
		}
		if err := e.wait(ctx, limit); err != nil {
			l.release(key, e)

			return nil, err
		}
	}

	var once sync.Once

	return func() {
		once.Do(func() {
			<-e.sem
			l.release(key, e)
		})
	}, nil
}

// wait takes the token, or gives up when ctx ends or after limit.
func (e *entry) wait(ctx context.Context, limit *time.Duration) error {
	var over <-chan time.Time // never, without a limit
	if limit != nil {
		timer := time.NewTimer(*limit)
		defer timer.Stop()
		over = timer.C
	}
	select {
	case e.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-over:
		return ErrLimit
	}
}

// Len returns the number of keys currently held or waited for.
func (l *Map) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return len(l.m)
}

func (l *Map) release(key string, e *entry) {
	l.mu.Lock()
	e.refs--
	if e.refs == 0 {
		delete(l.m, key)
	}
	l.mu.Unlock()
}
