// Package keycache holds a webhook verification key and coordinates
// fetching it for the webhook handlers in this module.
//
// All fetches go through one shared call at a time. The call runs on
// a context detached from the cancellation of whoever started it and
// bounded by [FetchTimeout], so one client disconnecting does not fail
// the fetch for the others, and a provider that never returns cannot
// hold requests for longer than that bound. Each waiter stops waiting
// when its own context ends.
//
// Throttled refreshes ([Cache.Refresh]) start at most one fetch per
// [RefreshInterval] after a success and per [FailureBackoff] after a
// failure, whatever triggered them.
package keycache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	// RefreshInterval is the minimum pause after a successful fetch
	// before a throttled refresh may fetch again. Each refresh costs a
	// call to the bank, and a mismatching key id on an incoming request
	// is enough to ask for one.
	RefreshInterval = 30 * time.Second

	// FailureBackoff is the minimum pause after a failed fetch. It is
	// shorter than RefreshInterval so a brief upstream failure heals
	// quickly, while a long one still costs one call per interval
	// instead of one per request.
	FailureBackoff = 5 * time.Second

	// FetchTimeout bounds a single fetch. Mono gives the receiver 5 s
	// to answer a personal webhook; a fetch made inside a request has
	// to leave time for verification and the callback.
	FetchTimeout = 3 * time.Second

	// MaxHungFetches caps provider calls that outlived their timeout and
	// are still running. Each one holds a goroutine the cache cannot
	// stop; at the cap the cache fails fetches without calling the
	// provider until one of them returns.
	MaxHungFetches = 4
)

var (
	// ErrNoKey is returned when a provider reports success but returns
	// no key.
	ErrNoKey = errors.New("key provider returned no key")
	// ErrTooManyHung is returned instead of calling the provider while
	// [MaxHungFetches] earlier calls are still running past their
	// timeout.
	ErrTooManyHung = errors.New("key provider: too many earlier calls still running past their timeout")
	// ErrBackoff is returned by [Cache.Load] when no key is cached and
	// the last fetch failed less than [FailureBackoff] ago.
	ErrBackoff = errors.New("key fetch failed recently; next attempt after backoff")
)

// Fetcher loads the current key. It should honor ctx, but the cache
// does not rely on it: a fetch that outlives [FetchTimeout] is
// abandoned and its result discarded. Abandoned calls that never
// return are capped by [MaxHungFetches].
type Fetcher[T any] func(ctx context.Context) (*T, error)

// Cache holds the latest key of type T. The zero value is ready to use
// and holds no key. A Cache must not be copied after first use.
type Cache[T any] struct {
	// Now, Timeout and OnWait exist for tests. Set them before the
	// cache is shared between goroutines.

	// Now replaces time.Now when non-nil.
	Now func() time.Time
	// Timeout replaces FetchTimeout when > 0.
	Timeout time.Duration
	// OnWait, when non-nil, is called each time a caller starts
	// waiting for an unfinished fetch.
	OnWait func()
	// OnHungReturn, when non-nil, is called after an abandoned provider
	// call finally returns and has been taken off the hung count.
	OnHungReturn func()

	mu       sync.Mutex
	val      *T
	next     time.Time // throttled refreshes may not start before this
	inflight *call
	hung     int // abandoned provider calls still running
}

type call struct {
	done chan struct{}
	err  error // written before done is closed

	// Guarded by Cache.mu. A provider call is counted as hung only if
	// it was abandoned before it returned.
	returned  bool
	abandoned bool
}

type result[T any] struct {
	val *T
	err error
}

// Get returns the cached key, or nil if none has been loaded.
func (c *Cache[T]) Get() *T {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.val
}

// Refresh fetches a new key unless the throttle says it is too soon,
// joining a fetch already in progress. It returns nil without fetching
// when throttled; the cached key then stays as it is. The error is the
// fetch error, or ctx's error if ctx ended first.
func (c *Cache[T]) Refresh(ctx context.Context, fetch Fetcher[T]) error {
	c.mu.Lock()
	cl := c.inflight
	if cl == nil {
		if c.now().Before(c.next) {
			c.mu.Unlock()

			return nil
		}
		cl = c.startLocked(ctx, fetch)
	}
	c.mu.Unlock()

	return c.wait(ctx, cl)
}

// Load returns the cached key, fetching it first if none is cached.
// Concurrent first callers share one fetch. Within [FailureBackoff] of
// a failed fetch it returns [ErrBackoff] instead of fetching again.
// A successful fetch here opens the same [RefreshInterval] window as a
// refresh, so a caller that has just loaded the key does not refresh
// it again straight away.
func (c *Cache[T]) Load(ctx context.Context, fetch Fetcher[T]) (*T, error) {
	c.mu.Lock()
	if v := c.val; v != nil {
		c.mu.Unlock()

		return v, nil
	}
	cl := c.inflight
	if cl == nil {
		if c.now().Before(c.next) {
			c.mu.Unlock()

			return nil, ErrBackoff
		}
		cl = c.startLocked(ctx, fetch)
	}
	c.mu.Unlock()
	if err := c.wait(ctx, cl); err != nil {
		return nil, err
	}
	if v := c.Get(); v != nil {
		return v, nil
	}

	return nil, ErrNoKey
}

// Warm loads a key if none is cached, ignoring the throttle; it is a
// no-op when a key is already cached. It joins a fetch already in
// progress.
func (c *Cache[T]) Warm(ctx context.Context, fetch Fetcher[T]) error {
	c.mu.Lock()
	if c.val != nil {
		c.mu.Unlock()

		return nil
	}
	cl := c.inflight
	if cl == nil {
		cl = c.startLocked(ctx, fetch)
	}
	c.mu.Unlock()

	return c.wait(ctx, cl)
}

func (c *Cache[T]) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}

	return time.Now()
}

// startLocked starts the shared fetch. The caller holds c.mu.
func (c *Cache[T]) startLocked(ctx context.Context, fetch Fetcher[T]) *call {
	cl := &call{done: make(chan struct{})}
	if c.hung >= MaxHungFetches {
		// Calling the provider again would only park another goroutine
		// next to the ones that never came back.
		c.next = c.now().Add(FailureBackoff)
		cl.err = ErrTooManyHung
		close(cl.done)

		return cl
	}
	c.inflight = cl
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = FetchTimeout
	}
	// WithoutCancel keeps the initiator's values (trace spans, loggers)
	// but not its cancellation: other callers are waiting on this fetch.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	go c.run(fctx, cancel, cl, fetch)

	return cl
}

func (c *Cache[T]) run(ctx context.Context, cancel context.CancelFunc, cl *call, fetch Fetcher[T]) {
	defer cancel()

	// The provider runs in its own goroutine so that one ignoring ctx
	// cannot keep the call open past the timeout. Buffered: a late
	// result is dropped without blocking the goroutine forever.
	res := make(chan result[T], 1)
	go func() {
		var r result[T]
		defer func() {
			// This goroutine is not covered by net/http's recovery, so a
			// panicking provider would otherwise take the process down.
			if p := recover(); p != nil {
				r = result[T]{err: fmt.Errorf("key provider panicked: %v", p)}
			}
			c.mu.Lock()
			cl.returned = true
			wasHung := cl.abandoned
			if wasHung {
				c.hung--
			}
			c.mu.Unlock()
			res <- r
			if wasHung && c.OnHungReturn != nil {
				c.OnHungReturn()
			}
		}()
		r.val, r.err = fetch(ctx)
	}()

	var r result[T]
	select {
	case r = <-res:
	case <-ctx.Done():
		r.err = fmt.Errorf("key fetch: %w", ctx.Err())
	}
	if r.err == nil && r.val == nil {
		r.err = ErrNoKey
	}

	c.mu.Lock()
	if !cl.returned {
		cl.abandoned = true
		c.hung++
	}
	if r.err != nil {
		c.next = c.now().Add(FailureBackoff)
	} else {
		c.val = r.val
		c.next = c.now().Add(RefreshInterval)
	}
	cl.err = r.err
	c.inflight = nil
	c.mu.Unlock()
	close(cl.done)
}

func (c *Cache[T]) wait(ctx context.Context, cl *call) error {
	select {
	case <-cl.done:
		return cl.err
	default:
	}
	if c.OnWait != nil {
		c.OnWait()
	}
	select {
	case <-cl.done:
		return cl.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
