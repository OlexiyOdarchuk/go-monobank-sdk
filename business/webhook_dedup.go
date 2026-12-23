package business

import (
	"container/list"
	"context"
	"sync"
)

// Deduper is the memory of payment events a [WebhookHandler] has already
// processed, so an event the bank delivers again is answered 200 without
// running OnEvent.
//
// The key is [WebhookEvent.DedupKey], or [UnparsedWebhook.DedupKey] for an
// event the SDK could not read. The handler calls Has(key) before the
// caller's function and Add(key) only after it succeeds: recording first
// would answer the delivery that follows a failure 200, and the payment
// would be lost.
//
// The default is [NewMemoryDeduper], which is empty after a restart and is
// not shared between instances. For production prefer a store that lasts: a
// unique index on the key next to the payment, without an expiry, because
// the bank does not say how many times or for how long it repeats a
// delivery. When one store serves several companies, add the company to the
// key.
//
// Has and Add must not panic: the handler does not recover from a panic
// in them, and a key whose Add panicked can be handled again by a
// repeated delivery. Use [ContextDeduper] for a store that can fail.
type Deduper interface {
	// Has reports whether key was recorded by a previous Add.
	Has(key string) bool
	// Add records key as processed. Repeated Adds for the same key are a
	// no-op.
	Add(key string)
}

// ContextDeduper is the variant of [Deduper] for stores whose calls take a
// context and can fail, such as Redis or SQL. Set it as
// [WebhookHandlerOptions.DedupContext], which also says how the handler
// answers when a call fails. The order of the calls and the keys are the
// same as for Deduper.
//
// Report a failure by returning an error, not by panicking: the handler
// does not recover from a panic in Has or Add, and a key whose Add
// panicked can be handled again by a repeated delivery.
type ContextDeduper interface {
	// Has reports whether key was recorded by a previous Add.
	Has(ctx context.Context, key string) (bool, error)
	// Add records key as processed. Repeated Adds for the same key must be
	// safe.
	Add(ctx context.Context, key string) error
}

// ClaimState is what [ClaimDeduper.Claim] found for a key.
type ClaimState int

const (
	// ClaimAcquired means the caller now holds the key and runs the
	// function; the handler then calls Complete or Release.
	ClaimAcquired ClaimState = iota + 1
	// ClaimDone means the key was completed earlier: the delivery is
	// answered 200 without running the function.
	ClaimDone
	// ClaimBusy means someone else (usually another instance) holds the key
	// and has neither completed nor released it. The handler answers 503, so
	// the bank delivers the event again later.
	ClaimBusy
)

// ClaimDeduper is a deduper whose check and record are one atomic step, for
// several instances that share one store. Set it as
// [WebhookHandlerOptions.DedupClaim], which also says how the handler
// answers when a call fails. Keys are the same as for [Deduper].
//
// Claim must be atomic for everyone sharing the store: of several
// concurrent Claims of an absent key exactly one returns ClaimAcquired (for
// example Redis SET key value NX PX lease, or SQL INSERT … ON CONFLICT DO
// NOTHING). A claim that is neither completed nor released should expire
// after a lease, so an instance that stopped inside OnEvent does not hold
// the key forever. The lease has to be longer than
// [WebhookHandlerOptions.EventTimeout] plus 2 s (32 s with the default),
// since OnEvent may run that long after Claim and Complete then gets 2 s,
// and shorter than the 5 minutes or so after which the bank repeats a
// delivery. With the default EventTimeout, 60 s is a good value. Complete
// marks the key done, for good if the store allows it; Release drops the
// claim, so the next delivery runs OnEvent.
//
// Claim runs on the context OnEvent gets. The handler calls Complete or
// Release only for a key it acquired, once, on a context that the request
// ending does not cancel, bounded by 2 s. Within one handler a key is held
// by one request at a time, so an implementation that must not complete or
// drop a claim that expired and was acquired by someone else can keep a
// per-key token from Claim until Complete or Release.
//
// A Claim that returns an error may still have taken the key in the store
// (for example when the reply was lost); deliveries of the event then get
// 503 until the lease ends.
//
// Report a failure by returning an error, not by panicking: the handler
// does not recover from a panic in Claim, Complete or Release. A key
// whose Complete or Release panicked can stay held until the lease ends,
// with 503 for repeated deliveries; after that a repeated delivery can
// run OnEvent again, even if it had succeeded.
type ClaimDeduper interface {
	// Claim acquires key, or reports that it is done or held by someone
	// else.
	Claim(ctx context.Context, key string) (ClaimState, error)
	// Complete marks an acquired key as processed.
	Complete(ctx context.Context, key string) error
	// Release drops an acquired key without marking it processed.
	Release(ctx context.Context, key string) error
}

// recordOnly adapts a [ContextDeduper] to [ClaimDeduper] so the handler has
// a single code path: a key it has not recorded is always acquired, and
// there is nothing to release.
type recordOnly struct{ d ContextDeduper }

func (r recordOnly) Claim(ctx context.Context, key string) (ClaimState, error) {
	seen, err := r.d.Has(ctx, key)
	switch {
	case err != nil:
		return 0, err
	case seen:
		return ClaimDone, nil
	default:
		return ClaimAcquired, nil
	}
}

func (r recordOnly) Complete(ctx context.Context, key string) error { return r.d.Add(ctx, key) }

func (recordOnly) Release(context.Context, string) error { return nil }

// legacyDeduper adapts a [Deduper] to [ContextDeduper] so the handler has a
// single code path.
type legacyDeduper struct{ d Deduper }

func (l legacyDeduper) Has(_ context.Context, key string) (bool, error) { return l.d.Has(key), nil }

func (l legacyDeduper) Add(_ context.Context, key string) error {
	l.d.Add(key)

	return nil
}

// defaultMemoryCapacity is the capacity of a [MemoryDeduper] built with a
// capacity ≤ 0, or used as a zero value. It is above the 1024 of the SDK's
// other handlers, because the bank does not say for how long it repeats a
// delivery.
const defaultMemoryCapacity = 10000

// NewMemoryDeduper returns an in-memory LRU [Deduper] with the given
// capacity. A capacity ≤ 0 means 10000.
func NewMemoryDeduper(capacity int) *MemoryDeduper {
	d := &MemoryDeduper{}
	d.init(capacity)

	return d
}

// MemoryDeduper is a fixed-size LRU set of strings, safe for concurrent
// use. The zero value is ready to use, with a capacity of 10000. Keys do not
// expire with time: only the capacity limits them, and once it is reached
// the least recently used key is forgotten, as is everything after a
// restart. A delivery whose key was forgotten runs OnEvent again.
type MemoryDeduper struct {
	mu       sync.Mutex
	capacity int
	order    *list.List
	index    map[string]*list.Element
}

// init sets the deduper up once, so a zero value records keys instead of
// panicking in Add after OnEvent has run. Called with mu held, or before d
// is shared.
func (d *MemoryDeduper) init(capacity int) {
	if d.order != nil {
		return
	}
	if capacity <= 0 {
		capacity = defaultMemoryCapacity
	}
	d.capacity = capacity
	d.order = list.New()
	d.index = make(map[string]*list.Element)
}

// Has reports whether key is currently in the set, refreshing its recency
// (a lookup counts as use).
func (d *MemoryDeduper) Has(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	el, ok := d.index[key]
	if ok {
		d.order.MoveToFront(el)
	}

	return ok
}

// Add records key as seen. A no-op for an empty key. When the capacity is
// reached, the least recently used key is evicted.
func (d *MemoryDeduper) Add(key string) {
	if key == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.init(d.capacity)

	if el, ok := d.index[key]; ok {
		d.order.MoveToFront(el)

		return
	}
	if d.order.Len() == d.capacity {
		if oldest := d.order.Back(); oldest != nil {
			delete(d.index, oldest.Value.(string))
			d.order.Remove(oldest)
		}
	}
	d.index[key] = d.order.PushFront(key)
}

// Len returns the current number of keys (for diagnostics and metrics).
func (d *MemoryDeduper) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.order == nil {
		return 0
	}

	return d.order.Len()
}
