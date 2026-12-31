package acquiring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/memdedup"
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
// A store that several handlers share needs a prefix of its own for each: a
// key does not say which package or SDK made it.
//
// Has and Add must not panic: the handler does not recover from a panic
// in them, and a key whose Add panicked can be handled again by a
// repeated delivery. They get no context, so the handler cannot end a slow
// one. Use [ContextDeduper] for a store that can fail or be slow.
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
// Each call gets 2 s; return ctx.Err() when they run out: the handler cannot
// stop a call that ignores its context.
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
// Claim must be atomic for everyone sharing the store: of several concurrent
// Claims of an absent key exactly one returns ClaimAcquired (for example Redis
// SET key value NX PX lease, or SQL INSERT … ON CONFLICT DO NOTHING). A claim
// that is neither completed nor released should expire after a lease, so a
// replica that stopped inside OnEvent does not hold the key forever. Make the
// lease longer than [WebhookHandlerOptions.EventTimeout] plus 4 s (34 s with
// the default), since Claim itself may take 2 s, OnEvent then runs that long
// and Complete gets 2 s: a delivery that finds the claim expired runs OnEvent
// again. Complete marks the key done for as long as redeliveries are possible;
// Release drops the claim so that the next delivery runs OnEvent.
//
// Each call gets 2 s; return ctx.Err() when they run out: the handler cannot
// stop a call that ignores its context. The context does not end with the
// request. A Claim that fails is answered 503. The handler calls Complete or
// Release only for a key it acquired, once, on a context that the request
// ending does not cancel, bounded by 2 s. Within one handler a key is held by
// one request at a time, and a claim that expired and was acquired by someone
// else cannot be told from it here: see [TokenDeduper].
//
// Keep the lease short, tens of seconds: while it runs, redeliveries
// of a key whose holder stopped get 503, and Mono redelivers only a few
// times. A Claim that returns an error may still have taken the key in
// the store (for example when the reply was lost or came after the 2 s).
// The handler does not release it, since the key may be somebody else's,
// so it stays held until the lease ends; a [TokenDeduper] can have it
// released. A delivery lost to either case can be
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

// TokenDeduper is a [ClaimDeduper] that tells one claim of a key from another.
// Set it as [WebhookHandlerOptions.DedupToken]; the keys, the lease and the
// answers are those of ClaimDeduper.
//
// Claim returns, with ClaimAcquired, a token that no other claim has, and the
// handler gives it back to Complete or Release. A replica whose lease ran out
// while OnEvent was still running can find the key taken by another one; the
// token shows the store that the claim is no longer the caller's, so Complete
// and Release then change nothing and return an error. Compare the token and
// write in one step: a script in Redis, WHERE key = … AND token = … in SQL.
//
// The handler treats that error as any other of Complete or Release: the event
// is handled, the answer stays 200, and OnError gets the error.
//
// A Claim that fails may still have taken the key in the store, for example
// when its 2 s ran out before the reply came. Return the token with the error
// then, if the token was made before the store was asked: the handler answers
// 503 and calls Release with that token, which frees the key if it was taken.
// The error of this Release is not reported. The Release gets 2 s too and the
// 503 comes after it, up to 7 s after the delivery arrived. A claim that the
// store takes only after the Release stays until the lease ends, as does one
// without a token.
//
// The token has to be the one this call made, never one read from the store:
// with that one the handler would release another claim.
//
// Each call gets 2 s; return ctx.Err() when they run out: the handler cannot
// stop a call that ignores its context.
type TokenDeduper interface {
	// Claim acquires key, or reports that it is done or held by someone
	// else. The token counts with ClaimAcquired and
	// with an error.
	Claim(ctx context.Context, key string) (state ClaimState, token string, err error)
	// Complete marks key as processed if it is still held with token.
	Complete(ctx context.Context, key, token string) error
	// Release drops key without marking it processed if it is still held
	// with token.
	Release(ctx context.Context, key, token string) error
}

// recordOnly adapts a [ContextDeduper] to [TokenDeduper] so the handler has a
// single code path: a key it has not recorded is always acquired, and there
// is nothing to release.
type recordOnly struct{ d ContextDeduper }

func (r recordOnly) Claim(ctx context.Context, key string) (ClaimState, string, error) {
	seen, err := r.d.Has(ctx, key)
	switch {
	case err != nil:
		return 0, "", err
	case seen:
		return ClaimDone, "", nil
	default:
		return ClaimAcquired, "", nil
	}
}

func (r recordOnly) Complete(ctx context.Context, key, _ string) error { return r.d.Add(ctx, key) }

func (recordOnly) Release(context.Context, string, string) error { return nil }

// untokened adapts a [ClaimDeduper] to [TokenDeduper].
type untokened struct{ d ClaimDeduper }

func (u untokened) Claim(ctx context.Context, key string) (ClaimState, string, error) {
	state, err := u.d.Claim(ctx, key)

	return state, "", err
}

func (u untokened) Complete(ctx context.Context, key, _ string) error { return u.d.Complete(ctx, key) }

func (u untokened) Release(ctx context.Context, key, _ string) error { return u.d.Release(ctx, key) }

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

// NewMemoryDeduper returns an in-memory LRU [Deduper] with the given
// capacity. A capacity ≤ 0 means 100 000.
func NewMemoryDeduper(capacity int) *MemoryDeduper {
	d := &MemoryDeduper{}
	d.set.Init(capacity)

	return d
}

// MemoryDeduper is a set of the last keys used, safe for concurrent use. The
// zero value is ready to use, with a capacity of 100 000. A set grows as keys
// come; a full one of that capacity takes about 13 to 25 MB.
//
// Once more keys are recorded than the capacity, the least recently used one
// is forgotten, as is everything after a restart, and a delivery with that key
// runs OnEvent again. When a key used less than 20 minutes ago is forgotten,
// the handler says so to OnError, at most once in that time; the text names no
// key. The 20 minutes are an assumption, as the docs do not say for how long an
// event is repeated.
//
// It is a [TokenDeduper] too: set as [WebhookHandlerOptions.DedupToken] of
// several handlers of one process, it lets only one of them run an event at a
// time. A claim in it has no lease and stays until Complete or Release.
type MemoryDeduper struct{ set memdedup.Set }

// Has reports whether key is in the set. A lookup counts as a use.
func (d *MemoryDeduper) Has(key string) bool { return d.set.Has(key) }

// Add records key, in place of the least recently used one when the set is
// full. An empty key is ignored.
func (d *MemoryDeduper) Add(key string) { d.set.Add(key) }

// Claim implements [TokenDeduper]. It never returns an error.
func (d *MemoryDeduper) Claim(_ context.Context, key string) (ClaimState, string, error) {
	state, token := d.set.Claim(key)

	return ClaimState(state), token, nil
}

// Complete implements [TokenDeduper].
func (d *MemoryDeduper) Complete(_ context.Context, key, token string) error {
	return d.set.Complete(key, token)
}

// Release implements [TokenDeduper].
func (d *MemoryDeduper) Release(_ context.Context, key, token string) error {
	return d.set.Release(key, token)
}

// Len returns the number of keys recorded, for diagnostics and metrics.
func (d *MemoryDeduper) Len() int { return d.set.Len() }

// memorySet returns the set of d when d is a [MemoryDeduper], else nil.
func memorySet(d any) *memdedup.Set {
	if m, ok := d.(*MemoryDeduper); ok && m != nil {
		return &m.set
	}

	return nil
}
