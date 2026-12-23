package webhook

import (
	"container/list"
	"context"
	"sync"
)

// Deduper is the memory of transaction IDs the handler has already
// processed successfully, so duplicate deliveries from Mono can be
// short-acknowledged.
//
// Transaction ids are unique: monobank support (December 2026) said
// every value is unique and does not repeat on another account of the
// same client, so the id alone identifies a transaction.
//
// Mono retries failed deliveries after 60 and 600 seconds. The
// handler calls Has(id) before running OnEvent and Add(id) only
// after a successful OnEvent. This is critical: if id is recorded
// before OnEvent runs, a transient failure (HTTP 500) "poisons" the
// deduper and the next retry from Mono is silently acked without
// running OnEvent again.
//
// The default ([NewMemoryDeduper], used when the options set no
// deduper) is an in-memory LRU, safe for concurrent use. Each process
// has its own. Plug in your own implementation (Redis, SQLite etc.)
// through this interface — handy when state must be shared across
// service replicas.
//
// Has and Add must not panic: the handler does not recover from a panic
// in them, and a key whose Add panicked can be handled again by a
// repeated delivery. Use [ContextDeduper] for a store that can fail.
type Deduper interface {
	// Has reports whether id was recorded by a previous Add.
	Has(id string) bool
	// Add records id as processed. Calling Add for the same id
	// multiple times is safe (a no-op for an existing entry).
	Add(id string)
}

// ContextDeduper is the variant of [Deduper] for stores whose calls
// take a context and can fail, such as Redis or SQL. Plug it in via
// [Options.DedupContext]; the handler uses it in the same order as
// Deduper: Has before OnEvent, Add only after OnEvent succeeded.
//
// See [Options.DedupContext] for how the handler answers when Has or
// Add fails.
//
// Report a failure by returning an error, not by panicking: the handler
// does not recover from a panic in Has or Add, and a key whose Add
// panicked can be handled again by a repeated delivery.
type ContextDeduper interface {
	// Has reports whether key was recorded by a previous Add.
	Has(ctx context.Context, key string) (bool, error)
	// Add records key as processed. Calling Add for the same key
	// multiple times must be safe.
	Add(ctx context.Context, key string) error
}

// ClaimState is what [ClaimDeduper.Claim] found for a transaction id.
type ClaimState int

const (
	// ClaimAcquired means the caller now holds the id and runs
	// OnEvent; the handler then calls Complete or Release.
	ClaimAcquired ClaimState = iota + 1
	// ClaimDone means the id was completed earlier: the delivery is
	// acknowledged without running OnEvent.
	ClaimDone
	// ClaimBusy means someone else (usually another replica) holds the
	// id and has neither completed nor released it. The handler
	// answers 503, so Mono delivers the event again later.
	ClaimBusy
)

// ClaimDeduper is a deduper whose check and record are one atomic
// step, for several replicas that share one store. Plug it in via
// [Options.DedupClaim]. Keys are transaction ids, as for [Deduper].
//
// Claim must be atomic for everyone sharing the store: of several
// concurrent Claims of an absent id exactly one returns ClaimAcquired
// (for example Redis SET key value NX PX lease, or SQL INSERT … ON
// CONFLICT DO NOTHING). A claim that is neither completed nor released
// should expire after a lease, so a replica that stopped inside
// OnEvent does not hold the id forever. Make the lease longer than
// [Options.EventTimeout] plus 2 s (32 s with the default), since
// OnEvent may run that long after Claim and Complete then gets 2 s,
// and shorter than Mono's first redelivery, 60 s later: a delivery
// that finds the claim expired runs OnEvent again. Complete marks the
// id done for as long as redeliveries are possible; Release drops the
// claim so that the next delivery runs OnEvent.
//
// Claim runs on the context OnEvent gets ([Options.EventTimeout]).
// The handler calls Complete or Release only for an id it acquired,
// once, on a context that the request ending does not cancel, bounded
// by 2 s. Within one handler an id is held by one request at a time,
// so an implementation that must not complete or drop a claim that
// expired and was acquired by someone else can keep a per-id token
// from Claim until Complete or Release.
//
// Keep the lease under a minute: while it runs, redeliveries of
// an id whose holder stopped get 503, and each counts toward Mono
// disabling the webhook. A Claim that returns an error may still have
// taken the id in the store (for example when the reply was lost); the
// id then stays held until the lease ends. A transaction lost to either
// case can be recovered from the account statement.
//
// See [Options.DedupClaim] for how the handler answers when a call
// fails.
//
// Report a failure by returning an error, not by panicking: the handler
// does not recover from a panic in Claim, Complete or Release. An id
// whose Complete or Release panicked can stay held until the lease ends,
// with 503 for repeated deliveries; after that a repeated delivery can
// run OnEvent again, even if it had succeeded.
type ClaimDeduper interface {
	// Claim acquires id, or reports that it is done or held by
	// someone else.
	Claim(ctx context.Context, id string) (ClaimState, error)
	// Complete marks an acquired id as processed.
	Complete(ctx context.Context, id string) error
	// Release drops an acquired id without marking it processed.
	Release(ctx context.Context, id string) error
}

// recordOnly adapts a [ContextDeduper] to [ClaimDeduper] so the
// handler has a single code path: an id it has not recorded is always
// acquired, and there is nothing to release.
type recordOnly struct{ d ContextDeduper }

func (r recordOnly) Claim(ctx context.Context, id string) (ClaimState, error) {
	seen, err := r.d.Has(ctx, id)
	switch {
	case err != nil:
		return 0, err
	case seen:
		return ClaimDone, nil
	default:
		return ClaimAcquired, nil
	}
}

func (r recordOnly) Complete(ctx context.Context, id string) error { return r.d.Add(ctx, id) }

func (recordOnly) Release(context.Context, string) error { return nil }

// legacyDeduper adapts a [Deduper] to [ContextDeduper] so the handler
// has a single code path.
type legacyDeduper struct{ d Deduper }

func (l legacyDeduper) Has(_ context.Context, key string) (bool, error) { return l.d.Has(key), nil }

func (l legacyDeduper) Add(_ context.Context, key string) error {
	l.d.Add(key)

	return nil
}

// defaultMemoryCapacity is the capacity of a [MemoryDeduper] built with
// a capacity ≤ 0, or used as a zero value, and so of the deduper a
// handler uses by default. The same as in the business package and in
// monobank-rs.
const defaultMemoryCapacity = 10000

// NewMemoryDeduper returns an in-memory LRU [Deduper] with the given
// capacity. A capacity of ≤ 0 means 10 000.
func NewMemoryDeduper(capacity int) *MemoryDeduper {
	d := &MemoryDeduper{}
	d.init(capacity)

	return d
}

// MemoryDeduper is an LRU set of strings with a fixed size; safe for
// concurrent use. The zero value is ready to use, with a capacity of
// 10 000. Once more ids are recorded than the capacity, the least recently
// used one is forgotten (as is everything after a restart), and a
// redelivery with that id runs OnEvent again.
type MemoryDeduper struct {
	mu       sync.Mutex
	capacity int
	order    *list.List
	index    map[string]*list.Element
}

// init sets the deduper up once, so a zero value records ids instead of
// panicking in Add after OnEvent has run. Called with mu held, or before
// d is shared.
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

// Has reports whether id is currently in the set. As a side effect
// it refreshes its recency (making it MRU), because a lookup counts
// as "use".
func (d *MemoryDeduper) Has(id string) bool {
	if id == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.index[id]
	if ok {
		d.order.MoveToFront(d.index[id])
	}
	return ok
}

// Add records id as seen. A no-op for an empty id. When capacity is
// reached, evicts the least recently used entry.
func (d *MemoryDeduper) Add(id string) {
	if id == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.init(d.capacity)

	if el, ok := d.index[id]; ok {
		d.order.MoveToFront(el)
		return
	}
	if d.order.Len() == d.capacity {
		if oldest := d.order.Back(); oldest != nil {
			delete(d.index, oldest.Value.(string))
			d.order.Remove(oldest)
		}
	}
	d.index[id] = d.order.PushFront(id)
}

// Len returns the current number of ids. Useful for diagnostics
// (metrics, debugging).
func (d *MemoryDeduper) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.order == nil {
		return 0
	}

	return d.order.Len()
}
