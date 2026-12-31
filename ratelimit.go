package monobank

import (
	"container/list"
	"context"
	"math"
	"sync"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/limitkey"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retrywait"
)

// RateLimiter throttles outbound requests. Implementations must be safe
// for concurrent use. [Wait] blocks until a token is available or ctx
// is canceled.
//
// The signature matches *golang.org/x/time/rate.Limiter.Wait — any
// existing limiter can be dropped in without a wrapper.
type RateLimiter interface {
	Wait(ctx context.Context) error
}

// Limiter is a token bucket whose waiting calls are served in the order
// they came. The bucket refills at one token every every; up to burst
// tokens are stored at once. Safe for concurrent use.
//
// A wait that is cancelled costs nothing: the calls behind it move up. A
// wait that would last until the deadline of its context or longer is
// refused at once, with an error that matches [context.DeadlineExceeded];
// it costs nothing either.
//
// Mono's documented limits:
//
//   - /personal/client-info — 1 call per 60 s (every=time.Minute, burst=1)
//   - /personal/statement/{account}/… — 1 call per 60 s
//
// The spec does not say whether the statement limit counts per account
// or per token. monobank support (December 2026) said it counts per
// token. A single [Limiter] shared by all statement calls is therefore
// the safe choice: per-account buckets ([KeyedLimiter]) would risk 429.
type Limiter struct {
	every time.Duration
	// saved is how long the tokens of a full bucket but one take to refill.
	saved time.Duration

	mu sync.Mutex
	// full is when the bucket is full if nobody takes a token before.
	full time.Time
	// queue holds a chan struct{} for each waiting call. It is closed when
	// the call becomes the first; only the first one takes a token.
	queue list.List
}

// NewLimiter returns a limiter that allows one request every every
// with short bursts up to burst. every <= 0 means "no limit" — Wait
// always returns immediately. burst < 1 is normalized to 1.
//
//	// 1 request per 60 seconds (as in /personal/client-info)
//	lim := monobank.NewLimiter(time.Minute, 1)
//	cli := personal.New(token, monobank.WithRateLimiter(lim))
func NewLimiter(every time.Duration, burst int) *Limiter {
	return &Limiter{every: every, saved: times(every, max(burst, 1)-1)}
}

// times is d*n, or the longest duration when that does not fit.
func times(d time.Duration, n int) time.Duration {
	if n > 0 && d > math.MaxInt64/time.Duration(n) {
		return math.MaxInt64
	}

	return d * time.Duration(n)
}

// Wait blocks until it is the turn of this call and a token is there, or
// until ctx is done. See [Limiter] for a ctx whose deadline is too near.
func (l *Limiter) Wait(ctx context.Context) error {
	if err := nilctx.Err(ctx); err != nil {
		return err
	}
	if l.every <= 0 {
		return nil
	}
	deadline, _ := ctx.Deadline()
	turn, err := l.enter(time.Now(), deadline)
	if err != nil || turn == nil {
		return err
	}
	select {
	case <-ctx.Done():
		l.leave(turn)

		return ctx.Err()
	case <-turn.Value.(chan struct{}): //nolint:forcetypeassert // enter puts nothing else there
	}
	for {
		// The turn may come at the same moment as the end of ctx.
		if err := ctx.Err(); err != nil {
			l.leave(turn)

			return err
		}
		wait := l.take(time.Now(), turn)
		if wait <= 0 {
			return nil
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

// enter takes a token at now if there is one and nobody waits for it, and
// returns nil. Otherwise it puts the call at the end of the queue, unless its
// token comes at the deadline or later. A zero deadline is none.
func (l *Limiter) enter(now, deadline time.Time) (*list.Element, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := l.next(now)
	if l.queue.Len() == 0 && !next.After(now) {
		l.spend(now)

		return nil, nil //nolint:nilnil // no turn to wait for
	}
	if !deadline.IsZero() && !next.Add(times(l.every, l.queue.Len())).Before(deadline) {
		return nil, retrywait.ErrPastDeadline
	}
	turn := make(chan struct{})
	if l.queue.Len() == 0 {
		close(turn)
	}

	return l.queue.PushBack(turn), nil
}

// take gives the first call of the queue its token, removes it from there and
// returns 0, or returns how long the token is still to come.
func (l *Limiter) take(now time.Time, turn *list.Element) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if next := l.next(now); next.After(now) {
		return next.Sub(now)
	}
	l.spend(now)
	l.remove(turn)

	return 0
}

// leave removes a call that will not wait any more.
func (l *Limiter) leave(turn *list.Element) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.remove(turn)
}

func (l *Limiter) remove(turn *list.Element) {
	first := l.queue.Front() == turn
	l.queue.Remove(turn)
	if next := l.queue.Front(); first && next != nil {
		close(next.Value.(chan struct{})) //nolint:forcetypeassert // enter puts nothing else there
	}
}

// next is when the next token is there. It is not after now if there is one.
func (l *Limiter) next(now time.Time) time.Time { return later(l.full, now).Add(-l.saved) }

// spend takes a token out at now.
func (l *Limiter) spend(now time.Time) { l.full = later(l.full, now).Add(l.every) }

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}

	return b
}

// limiterKeyType is the private context-key type, used to avoid
// collisions with keys from other packages.
type limiterKeyType struct{}

// WithLimiterKey returns a copy of ctx carrying key, which
// [KeyedLimiter] uses to pick the matching per-key bucket. If the
// key is absent from the context, KeyedLimiter uses the default of the
// route: all personal statement calls share one key, each personal
// payment route has its own, the Open Banking account calls use the
// consent id, and the other calls share "". An explicit
// key, including "", overrides these defaults, so one KeyedLimiter used
// for several tokens needs an explicit key per token.
//
//	ctx = monobank.WithLimiterKey(ctx, accountID)
//	txs, err := cli.Transactions(ctx, accountID, from, to)
//	if err != nil {
//		return err
//	}
func WithLimiterKey(ctx context.Context, key string) context.Context {
	if ctx == nil {
		return nil // the call refuses it with an error
	}

	return context.WithValue(ctx, limiterKeyType{}, key)
}

// limiterKeyFrom returns the key threaded through by [WithLimiterKey]
// or the default chosen by the route.
func limiterKeyFrom(ctx context.Context) string {
	v, ok := ctx.Value(limiterKeyType{}).(string)
	if !ok {
		return limitkey.From(ctx)
	}
	return v
}

// KeyedLimiter lazily creates a separate [Limiter] per key — for
// example the accountID. Note that monobank support (December 2026)
// said the /personal/statement limit ("не частіше ніж 1 раз у 60
// секунд") counts per token, so per-account keys for statements risk
// 429. Use KeyedLimiter only for limits known to be per key. Implements
// [RateLimiter]: the key is taken from the context via
// [WithLimiterKey].
//
//	// idleTTL=10*time.Minute — buckets that have not been used for
//	// 10 min are removed by a background sweeper so the map does
//	// not grow without bound in long-running processes.
//	klim := monobank.NewKeyedLimiter(time.Minute, 1, 10*time.Minute)
//	defer klim.Stop()
//
//	cli := personal.New(token, monobank.WithRateLimiter(klim))
//
//	for _, u := range users { // one token each
//	    ctx := monobank.WithLimiterKey(ctx, u.ID)
//	    txs, err := cli.Transactions(ctx, u.ID, from, to)
//	    // …
//	}
//
// Safe for concurrent use.
type KeyedLimiter struct {
	every   time.Duration
	burst   int
	idleTTL time.Duration

	mu       sync.Mutex
	limiters map[string]*keyedBucket

	stopCh   chan struct{}
	stopOnce sync.Once
}

type keyedBucket struct {
	lim        *Limiter
	lastAccess time.Time
	// waiters counts the WaitKey calls using lim right now. A bucket
	// with a waiter is not evicted: a caller arriving meanwhile would
	// get a fresh bucket and skip the waiter's limit.
	waiters int
}

// NewKeyedLimiter returns a limiter that, for each unique key, creates
// its own bucket with the every / burst parameters (as in [NewLimiter]).
//
// idleTTL > 0 starts a background sweeper that removes buckets not
// touched for longer than idleTTL (guards against memory leaks with a
// large number of unique keys). A bucket is removed only once it has
// refilled and nobody is waiting on it, so eviction never lets a
// request skip the limit; with a short idleTTL a bucket simply lives
// until it is full again. idleTTL <= 0 disables eviction; fine
// for short-lived CLI utilities, but long-running processes should
// always pass a reasonable value (for example, 10× every).
//
// Always call [KeyedLimiter.Stop] on shutdown (via defer right after
// construction) to stop the sweeper goroutine.
func NewKeyedLimiter(every time.Duration, burst int, idleTTL time.Duration) *KeyedLimiter {
	if burst < 1 {
		burst = 1
	}
	k := &KeyedLimiter{
		every:    every,
		burst:    burst,
		idleTTL:  idleTTL,
		limiters: make(map[string]*keyedBucket),
		stopCh:   make(chan struct{}),
	}
	if idleTTL > 0 {
		go k.sweep()
	}
	return k
}

// Stop stops the background sweeper, for every client that has this limiter;
// [Client.Close] calls it. Safe to call multiple times,
// and on a limiter without a sweeper (idleTTL <= 0) — in that case
// it is a no-op. After Stop the limiter still serves Wait/WaitKey
// calls correctly; the buckets are simply no longer evicted
// automatically.
func (k *KeyedLimiter) Stop() {
	k.stopOnce.Do(func() { close(k.stopCh) })
}

func (k *KeyedLimiter) sweep() {
	interval := k.idleTTL / 2
	if interval < time.Second {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-k.stopCh:
			return
		case now := <-t.C:
			k.evictIdle(now)
		}
	}
}

func (k *KeyedLimiter) evictIdle(now time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for key, b := range k.limiters {
		// Only a full bucket goes: a new one is full too, so the next
		// caller sees no difference. Evicting a bucket that has not
		// refilled would hand that caller tokens the limit has not
		// given yet.
		if b.waiters == 0 && now.Sub(b.lastAccess) > k.idleTTL && b.lim.fullAt(now) {
			delete(k.limiters, key)
		}
	}
}

// fullAt reports whether the bucket holds burst tokens at now.
func (l *Limiter) fullAt(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	return !l.full.After(now)
}

// WaitKey blocks until a token is available in the bucket for key.
// Handy when the caller does not want to thread the key through the
// context.
func (k *KeyedLimiter) WaitKey(ctx context.Context, key string) error {
	b := k.acquire(key)
	defer k.release(b)

	return b.lim.Wait(ctx)
}

// Wait implements [RateLimiter]. It extracts the key from the
// context via [WithLimiterKey]; if no key is present, it uses the
// default of the route, which is "" for most calls.
func (k *KeyedLimiter) Wait(ctx context.Context) error {
	if ctx == nil {
		return nilctx.Err(ctx)
	}

	return k.WaitKey(ctx, limiterKeyFrom(ctx))
}

// acquire returns the bucket for key, creating it if needed, and
// registers the caller as its waiter until [KeyedLimiter.release].
func (k *KeyedLimiter) acquire(key string) *keyedBucket {
	k.mu.Lock()
	defer k.mu.Unlock()
	b, ok := k.limiters[key]
	if !ok {
		b = &keyedBucket{lim: NewLimiter(k.every, k.burst)}
		k.limiters[key] = b
	}
	b.waiters++
	b.lastAccess = time.Now()

	return b
}

func (k *KeyedLimiter) release(b *keyedBucket) {
	k.mu.Lock()
	defer k.mu.Unlock()
	b.waiters--
	b.lastAccess = time.Now()
}
