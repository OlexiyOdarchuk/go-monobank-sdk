// Package keycache holds a webhook verification key and coordinates
// fetching it for the webhook handlers in this module.
//
// All fetches go through one shared call at a time. The call runs on
// a context detached from the cancellation of whoever started it and
// bounded by [FetchTimeout] (or, for [Cache.Warm], by the caller's
// deadline or [DefaultWarmTimeout]), so one client disconnecting does not fail
// the fetch for the others, and a provider that never returns cannot
// hold requests for longer than that bound. Each waiter stops waiting
// when its own context ends.
//
// Throttled refreshes ([Cache.Refresh]) start at most one fetch per
// [RefreshInterval] after a success and per [FailureBackoff] after a
// failure, whatever triggered them. A refresh is relative to a mark the
// caller took when its request arrived ([Cache.Mark]): a key fetched
// after the mark is good enough, so a burst of requests shares one
// fetch, and a caller can tell a key that is too old for it apart from
// a fresh one that simply does not match.
//
// monobank support (December 2026) said the bank's signing key has
// changed once in all time, recently; the answer did not mention the
// separate acquiring key. Keep refreshing on mismatch: a key can change.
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
	// before a throttled refresh may fetch again. Only a request whose
	// key is older than its arrival asks for a refresh, and anyone can
	// send such a request, so this caps what they cost: one call to the
	// bank per interval. It is short because a key rotated right after
	// a fetch is not picked up before the interval ends.
	RefreshInterval = 5 * time.Second

	// FailureBackoff is the minimum pause after a failed fetch, so a
	// long upstream failure costs one call per interval instead of one
	// per request.
	FailureBackoff = 5 * time.Second

	// FetchTimeout bounds a single fetch. Mono gives the receiver 5 s
	// to answer a personal webhook; a fetch made inside a request has
	// to leave time for verification and the callback.
	FetchTimeout = 3 * time.Second

	// DefaultWarmTimeout bounds a fetch started by [Cache.Warm] when the
	// caller's context has no deadline. Warm runs at startup, outside
	// any webhook's 5 s budget, so it may wait longer than a request.
	DefaultWarmTimeout = 10 * time.Second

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
	// ErrThrottled is returned by [Cache.Refresh] when the cached key
	// is older than the caller's mark and the throttle allows no fetch
	// yet.
	ErrThrottled = errors.New("key refresh throttled; next attempt after the refresh interval")
)

// Fetcher loads the current key. It should honor ctx, but the cache
// does not rely on it: a fetch that outlives [FetchTimeout] is
// abandoned and its result discarded. Abandoned calls that never
// return are capped by [MaxHungFetches].
type Fetcher[T any] func(ctx context.Context) (*T, error)

// Cache holds the latest key of type T. The zero value is ready to use
// and holds no key. A Cache must not be copied after first use.
type Cache[T any] struct {
	// Now, Timeout, WarmTimeout, OnWait and OnHungReturn exist for
	// tests. Set them before the cache is shared between goroutines.

	// Now replaces time.Now when non-nil.
	Now func() time.Time
	// Timeout replaces FetchTimeout when > 0.
	Timeout time.Duration
	// WarmTimeout replaces DefaultWarmTimeout when > 0.
	WarmTimeout time.Duration
	// OnWait, when non-nil, is called each time a caller starts
	// waiting for an unfinished fetch.
	OnWait func()
	// OnHungReturn, when non-nil, is called after an abandoned provider
	// call finally returns and has been taken off the hung count.
	OnHungReturn func()

	mu       sync.Mutex
	val      *T
	valSeq   uint64    // seq of the fetch that produced val
	started  uint64    // fetches started so far; the seq of the latest
	next     time.Time // throttled refreshes may not start before this
	inflight *call
	hung     int // abandoned provider calls still running
}

type call struct {
	done chan struct{}
	err  error  // written before done is closed
	seq  uint64 // 0 for a call that never reached the provider
	// warm marks a fetch started by Warm, whose bound can exceed a
	// request's.
	warm bool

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

// Mark returns a value to pass to [Cache.Refresh] later. Take it when a
// request arrives, before loading the key.
func (c *Cache[T]) Mark() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.started
}

// Refresh makes sure the cached key comes from a fetch started after
// mark was taken. It returns nil at once when it already does, joins a
// fetch in progress, or starts one unless the throttle says it is too
// soon. It returns [ErrThrottled] when no fetch started after mark can
// be had now (including when the only one to join had started before
// mark), the fetch error, or ctx's error if ctx ended first. Whatever
// it returns, [Cache.Get] holds the newest key there is.
func (c *Cache[T]) Refresh(ctx context.Context, mark uint64, fetch Fetcher[T]) error {
	c.mu.Lock()
	if c.val != nil && c.valSeq > mark {
		c.mu.Unlock()

		return nil
	}
	cl := c.inflight
	if cl == nil {
		if c.now().Before(c.next) {
			c.mu.Unlock()

			return ErrThrottled
		}
		cl = c.startLocked(ctx, fetch, time.Now().Add(c.requestTimeout()), false)
	}
	c.mu.Unlock()

	if err := c.wait(ctx, cl, c.requestTimeout()); err != nil {
		return err
	}
	if cl.seq <= mark {
		// That fetch may have read the key before the caller's request
		// was signed, and finishing it armed the throttle.
		return ErrThrottled
	}

	return nil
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
		cl = c.startLocked(ctx, fetch, time.Now().Add(c.requestTimeout()), false)
	}
	c.mu.Unlock()
	if err := c.wait(ctx, cl, c.requestTimeout()); err != nil {
		return nil, err
	}
	if v := c.Get(); v != nil {
		return v, nil
	}

	return nil, ErrNoKey
}

// Warm loads a key if none is cached, ignoring the throttle; it is a
// no-op when a key is already cached. It joins a fetch already in
// progress. A fetch Warm starts is bounded by ctx's deadline, or by
// [DefaultWarmTimeout] when ctx has none; request-path callers that
// join it still stop waiting after [FetchTimeout].
func (c *Cache[T]) Warm(ctx context.Context, fetch Fetcher[T]) error {
	c.mu.Lock()
	if c.val != nil {
		c.mu.Unlock()

		return nil
	}
	cl := c.inflight
	if cl == nil {
		deadline, ok := ctx.Deadline()
		if !ok {
			wt := c.WarmTimeout
			if wt <= 0 {
				wt = DefaultWarmTimeout
			}
			deadline = time.Now().Add(wt)
		}
		cl = c.startLocked(ctx, fetch, deadline, true)
	}
	c.mu.Unlock()

	return c.wait(ctx, cl, 0)
}

func (c *Cache[T]) requestTimeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}

	return FetchTimeout
}

func (c *Cache[T]) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}

	return time.Now()
}

// startLocked starts the shared fetch, bounded by deadline; warm marks
// a fetch started by Warm. The caller holds c.mu.
func (c *Cache[T]) startLocked(ctx context.Context, fetch Fetcher[T], deadline time.Time, warm bool) *call {
	cl := &call{done: make(chan struct{}), warm: warm}
	if c.hung >= MaxHungFetches {
		// Calling the provider again would only park another goroutine
		// next to the ones that never came back.
		c.next = c.now().Add(FailureBackoff)
		cl.err = ErrTooManyHung
		close(cl.done)

		return cl
	}
	c.started++
	cl.seq = c.started
	c.inflight = cl
	// WithoutCancel keeps the initiator's values (trace spans, loggers)
	// but not its cancellation: other callers are waiting on this fetch.
	fctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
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
		c.valSeq = cl.seq
		c.next = c.now().Add(RefreshInterval)
	}
	cl.err = r.err
	c.inflight = nil
	c.mu.Unlock()
	close(cl.done)
}

// wait waits for cl or for ctx to end. When cl was started by Warm and
// limit > 0, it also stops after limit: that keeps a request from
// waiting past its budget on a fetch with a longer bound. A fetch
// started by a request is already bounded by the same limit, so its
// outcome is always awaited.
func (c *Cache[T]) wait(ctx context.Context, cl *call, limit time.Duration) error {
	select {
	case <-cl.done:
		return cl.err
	default:
	}
	if c.OnWait != nil {
		c.OnWait()
	}
	var expired <-chan time.Time
	if limit > 0 && cl.warm {
		t := time.NewTimer(limit)
		defer t.Stop()
		expired = t.C
	}
	select {
	case <-cl.done:
		return cl.err
	case <-ctx.Done():
		return ctx.Err()
	case <-expired:
		return fmt.Errorf("key fetch: %w", context.DeadlineExceeded)
	}
}
