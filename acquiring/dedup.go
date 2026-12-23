package acquiring

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// Deduper is the memory of webhook deliveries the handler has already
// processed, so Mono's redeliveries can be short-acknowledged.
//
// Unlike the personal API (which carries a unique transaction ID), an
// acquiring webhook has no delivery id: one invoice produces several
// webhooks over its life (created → processing → success, card token
// updates, refunds), and a redelivery repeats the same signed body.
// [WebhookHandler] therefore keys a delivery by the invoiceId and the
// SHA-256 of the verified body ("<invoiceId>|<hex sha256>"). [DedupKey]
// builds a key from a parsed [InvoiceStatusResponse] for code that has
// no body.
//
// Deduplication does not order events: the docs warn that webhooks
// may arrive out of order and that the one with the larger
// modifiedDate is current. Compare modifiedDate against your stored
// state in OnEvent as well.
//
// The handler calls Has(key) before OnEvent and Add(key) only after
// OnEvent succeeds — recording before would "poison" the key so a
// transient 5xx is never retried.
//
// The default [NewMemoryDeduper], used when the options set no
// deduper, is an in-memory LRU, safe for concurrent use. Each process
// has its own. For production across replicas or restarts, plug in a
// persistent implementation (Redis, SQL): an in-memory set loses state
// on restart, which re-opens the replay window (acquiring payloads
// carry no freshness token — see [VerifyWebhookFresh]).
//
// Has and Add must not panic: the handler does not recover from a panic
// in them, and a key whose Add panicked can be handled again by a
// repeated delivery. Use [ContextDeduper] for a store that can fail.
type Deduper interface {
	// Has reports whether key was recorded by a previous Add.
	Has(key string) bool
	// Add records key as processed. Repeated Adds for the same key
	// are a no-op.
	Add(key string)
}

// ContextDeduper is the variant of [Deduper] for stores whose calls
// take a context and can fail, such as Redis or SQL. Plug it in via
// [WebhookHandlerOptions.DedupContext]; the handler uses it in the
// same order as Deduper: Has before OnEvent, Add only after OnEvent
// succeeded, with the same keys.
//
// See [WebhookHandlerOptions.DedupContext] for how the handler answers
// when Has or Add fails.
//
// Report a failure by returning an error, not by panicking: the handler
// does not recover from a panic in Has or Add, and a key whose Add
// panicked can be handled again by a repeated delivery.
type ContextDeduper interface {
	// Has reports whether key was recorded by a previous Add.
	Has(ctx context.Context, key string) (bool, error)
	// Add records key as processed. Repeated Adds for the same key
	// must be safe.
	Add(ctx context.Context, key string) error
}

// ClaimState is what [ClaimDeduper.Claim] found for a key.
type ClaimState int

const (
	// ClaimAcquired means the caller now holds the key and runs
	// OnEvent; the handler then calls Complete or Release.
	ClaimAcquired ClaimState = iota + 1
	// ClaimDone means the key was completed earlier: the delivery is
	// acknowledged without running OnEvent.
	ClaimDone
	// ClaimBusy means someone else (usually another replica) holds the
	// key and has neither completed nor released it. The handler
	// answers 503, so Mono delivers the body again later.
	ClaimBusy
)

// ClaimDeduper is a deduper whose check and record are one atomic
// step, for several replicas that share one store. Plug it in via
// [WebhookHandlerOptions.DedupClaim]. Keys are the same as for
// [Deduper].
//
// Claim must be atomic for everyone sharing the store: of several
// concurrent Claims of an absent key exactly one returns
// ClaimAcquired (for example Redis SET key value NX PX lease, or SQL
// INSERT … ON CONFLICT DO NOTHING). A claim that is neither completed
// nor released should expire after a lease, so a replica that stopped
// inside OnEvent does not hold the key forever. Make the lease longer
// than [WebhookHandlerOptions.EventTimeout] plus 2 s (32 s with the
// default), since OnEvent may run that long after Claim and Complete
// then gets 2 s: a delivery that finds the claim expired runs OnEvent
// again. Complete marks the key done for as long as redeliveries are
// possible; Release drops the claim so that the next delivery runs
// OnEvent.
//
// Claim runs on the context OnEvent gets
// ([WebhookHandlerOptions.EventTimeout]). The handler calls Complete or Release only for a key it acquired,
// once, on a context that the request ending does not cancel, bounded
// by 2 s. Within one handler a key is held by one request at a time,
// so an implementation that must not complete or drop a claim that
// expired and was acquired by someone else can keep a per-key token
// from Claim until Complete or Release.
//
// Keep the lease short, tens of seconds: while it runs, redeliveries
// of a key whose holder stopped get 503, and Mono redelivers only a few
// times. A Claim that returns an error may still have taken the key in
// the store (for example when the reply was lost); the key then stays
// held until the lease ends. A delivery lost to either case can be
// recovered with [Client.InvoiceStatus].
//
// See [WebhookHandlerOptions.DedupClaim] for how the handler answers
// when a call fails.
//
// Report a failure by returning an error, not by panicking: the handler
// does not recover from a panic in Claim, Complete or Release. A key
// whose Complete or Release panicked can stay held until the lease ends,
// with 503 for repeated deliveries; after that a repeated delivery can
// run OnEvent again, even if it had succeeded.
type ClaimDeduper interface {
	// Claim acquires key, or reports that it is done or held by
	// someone else.
	Claim(ctx context.Context, key string) (ClaimState, error)
	// Complete marks an acquired key as processed.
	Complete(ctx context.Context, key string) error
	// Release drops an acquired key without marking it processed.
	Release(ctx context.Context, key string) error
}

// recordOnly adapts a [ContextDeduper] to [ClaimDeduper] so the
// handler has a single code path: a key it has not recorded is always
// acquired, and there is nothing to release.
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

// legacyDeduper adapts a [Deduper] to [ContextDeduper] so the handler
// has a single code path.
type legacyDeduper struct{ d Deduper }

func (l legacyDeduper) Has(_ context.Context, key string) (bool, error) { return l.d.Has(key), nil }

func (l legacyDeduper) Add(_ context.Context, key string) error {
	l.d.Add(key)

	return nil
}

// DedupKey builds a dedup key from a parsed invoice state, for code
// that deduplicates webhooks without the raw body: invoiceId,
// modifiedDate, status and walletData.status joined with "|". It
// returns "" for a nil state or an empty invoiceId.
//
// Two states that differ only in fields outside the key share it. When
// you have the verified body, key on it instead, as [WebhookHandler]
// does: a redelivery repeats the body byte for byte.
func DedupKey(inv *InvoiceStatusResponse) string {
	if inv == nil || inv.InvoiceID == "" {
		return ""
	}
	var wallet WalletStatus
	if inv.WalletData != nil {
		wallet = inv.WalletData.Status
	}

	return inv.InvoiceID + "|" + inv.ModifiedDate + "|" + string(inv.Status) + "|" + string(wallet)
}

// deliveryKey is the key [WebhookHandler] dedups on. A redelivery
// repeats the signed body, and two different states of an invoice
// differ somewhere in it even when their modifiedDate is equal. The
// invoiceId prefix keeps keys readable in a store.
func deliveryKey(invoiceID string, body []byte) string {
	sum := sha256.Sum256(body)

	return invoiceID + "|" + hex.EncodeToString(sum[:])
}

// defaultMemoryCapacity is the capacity of a [MemoryDeduper] built with
// a capacity ≤ 0, or used as a zero value, and so of the deduper a
// handler uses by default. The same as in the business package and in
// monobank-rs.
const defaultMemoryCapacity = 10000

// NewMemoryDeduper returns an in-memory LRU [Deduper] with the given
// capacity. A capacity ≤ 0 means 10 000.
func NewMemoryDeduper(capacity int) *MemoryDeduper {
	d := &MemoryDeduper{}
	d.init(capacity)

	return d
}

// MemoryDeduper is a fixed-size LRU set of strings, safe for
// concurrent use. The zero value is ready to use, with a capacity of
// 10 000. Once more keys are recorded than the capacity, the least
// recently used one is forgotten (as is everything after a restart), and
// a redelivery with that key runs OnEvent again.
type MemoryDeduper struct {
	mu       sync.Mutex
	capacity int
	order    *list.List
	index    map[string]*list.Element
}

// init sets the deduper up once, so a zero value records keys instead
// of panicking in Add after OnEvent has run. Called with mu held, or
// before d is shared.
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

// Has reports whether key is currently in the set, refreshing its
// recency (a lookup counts as use).
func (d *MemoryDeduper) Has(key string) bool {
	if key == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	el, ok := d.index[key]
	if ok {
		d.order.MoveToFront(el)
	}
	return ok
}

// Add records key as seen. A no-op for an empty key. When capacity
// is reached, the least-recently-used entry is evicted.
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

// Len returns the current number of keys (for diagnostics/metrics).
func (d *MemoryDeduper) Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.order == nil {
		return 0
	}
	return d.order.Len()
}
