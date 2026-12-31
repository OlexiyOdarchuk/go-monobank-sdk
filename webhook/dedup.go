package webhook

import (
	"context"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/memdedup"
)

func init() {
	memdedup.WebhookSet = func(d any) *memdedup.Set { return memorySet(d) }
}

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
// A store that several handlers share needs a prefix of its own for each: a
// key does not say which package or SDK made it.
//
// Has and Add must not panic: the handler does not recover from a panic
// in them, and a key whose Add panicked can be handled again by a
// repeated delivery. They get no context, so the handler cannot end a slow
// one. Use [ContextDeduper] for a store that can fail or be slow.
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
// Each call gets 2 s, or less as the Record of a relay, where the calls for
// one event also have a limit together; return ctx.Err() when they run out: the handler cannot
// stop a call that ignores its context.
//
// See [Options.DedupContext] for how the handler answers
// when Has or Add fails.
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
// Claim must be atomic for everyone sharing the store: of several concurrent
// Claims of an absent id exactly one returns ClaimAcquired (for example Redis
// SET key value NX PX lease, or SQL INSERT … ON CONFLICT DO NOTHING). A claim
// that is neither completed nor released should expire after a lease, so a
// replica that stopped inside OnEvent does not hold the id forever. Make the
// lease longer than [Options.EventTimeout] plus 4 s (34 s with the default),
// since Claim itself may take 2 s, OnEvent then runs that long and Complete
// gets 2 s; with [Options.Relay], whose waits and Record come before
// OnEvent, plus 8 s (38 s). It should also be shorter than Mono's first
// redelivery, 60 s later: a delivery that finds the claim expired runs OnEvent again. Complete marks
// the id done for as long as redeliveries are possible; Release drops the
// claim so that the next delivery runs OnEvent.
//
// Each call gets 2 s; return ctx.Err() when they run out: the handler cannot
// stop a call that ignores its context. The context does not end with the
// request. A Claim that fails is answered 503. The handler calls Complete or
// Release only for an id it acquired, once, on a context that the request
// ending does not cancel, bounded by 2 s. Within one handler an id is held by
// one request at a time, and a claim that expired and was acquired by someone
// else cannot be told from it here: see [TokenDeduper].
//
// Keep the lease under a minute: while it runs, redeliveries of
// an id whose holder stopped get 503, and each counts toward Mono
// disabling the webhook. A Claim that returns an error may still have
// taken the id in the store (for example when the reply was lost or
// came after the 2 s). The handler does not release it, since the id may
// be somebody else's, so it stays held until the lease ends; a
// [TokenDeduper] can have it released. A transaction lost to either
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

// TokenDeduper is a [ClaimDeduper] that tells one claim of an id from another.
// Set it as [Options.DedupToken]; the ids, the lease and the answers
// are those of ClaimDeduper.
//
// Claim returns, with ClaimAcquired, a token that no other claim has, and the
// handler gives it back to Complete or Release. A replica whose lease ran out
// while OnEvent was still running can find the id taken by another one; the
// token shows the store that the claim is no longer the caller's, so Complete
// and Release then change nothing and return an error. Compare the token and
// write in one step: a script in Redis, WHERE id = … AND token = … in SQL.
//
// The handler treats that error as any other of Complete or Release: the event
// is handled, the answer stays 200, and OnError gets the error.
//
// A Claim that fails may still have taken the id in the store, for example
// when its 2 s ran out before the reply came. Return the token with the error
// then, if the token was made before the store was asked: the handler answers
// 503 and calls Release with that token, which frees the id if it was taken.
// The error of this Release is not reported. The Release gets 2 s too and the
// 503 comes after it, up to 7 s after the delivery arrived. A claim that
// the store takes only after the Release stays until the lease ends, as does
// one without a token.
//
// The token has to be the one this call made, never one read from the store:
// with that one the handler would release another claim.
//
// Each call gets 2 s; return ctx.Err() when they run out: the handler cannot
// stop a call that ignores its context.
type TokenDeduper interface {
	// Claim acquires id, or reports that it is done or held by someone
	// else. The token counts with ClaimAcquired and
	// with an error.
	Claim(ctx context.Context, id string) (state ClaimState, token string, err error)
	// Complete marks id as processed if it is still held with token.
	Complete(ctx context.Context, id, token string) error
	// Release drops id without marking it processed if it is still held
	// with token.
	Release(ctx context.Context, id, token string) error
}

// recordOnly adapts a [ContextDeduper] to [TokenDeduper] so the handler has a
// single code path: an id it has not recorded is always acquired, and there
// is nothing to release.
type recordOnly struct{ d ContextDeduper }

func (r recordOnly) Claim(ctx context.Context, id string) (ClaimState, string, error) {
	seen, err := r.d.Has(ctx, id)
	switch {
	case err != nil:
		return 0, "", err
	case seen:
		return ClaimDone, "", nil
	default:
		return ClaimAcquired, "", nil
	}
}

func (r recordOnly) Complete(ctx context.Context, id, _ string) error { return r.d.Add(ctx, id) }

func (recordOnly) Release(context.Context, string, string) error { return nil }

// untokened adapts a [ClaimDeduper] to [TokenDeduper].
type untokened struct{ d ClaimDeduper }

func (u untokened) Claim(ctx context.Context, id string) (ClaimState, string, error) {
	state, err := u.d.Claim(ctx, id)

	return state, "", err
}

func (u untokened) Complete(ctx context.Context, id, _ string) error { return u.d.Complete(ctx, id) }

func (u untokened) Release(ctx context.Context, id, _ string) error { return u.d.Release(ctx, id) }

// legacyDeduper adapts a [Deduper] to [ContextDeduper] so the handler
// has a single code path.
type legacyDeduper struct{ d Deduper }

func (l legacyDeduper) Has(_ context.Context, key string) (bool, error) { return l.d.Has(key), nil }

func (l legacyDeduper) Add(_ context.Context, key string) error {
	l.d.Add(key)

	return nil
}

// NewMemoryDeduper returns an in-memory LRU [Deduper] with the given
// capacity. A capacity ≤ 0 means 100 000.
func NewMemoryDeduper(capacity int) *MemoryDeduper {
	d := &MemoryDeduper{}
	d.set.Init(capacity)

	return d
}

// MemoryDeduper is a set of the last ids used, safe for concurrent use. The
// zero value is ready to use, with a capacity of 100 000. A set grows as ids
// come; a full one of that capacity takes about 13 to 25 MB, by the
// length of the ids.
//
// Once more ids are recorded than the capacity, the least recently used one
// is forgotten, as is everything after a restart, and a delivery with that id
// runs OnEvent again. When an id used less than 11 minutes ago is forgotten,
// the handler says so to OnError, at most once in that time; the text names no
// id. The 11 minutes are as the bank delivers an event again for that long
// (60 and 600 s after a failure).
//
// It is a [TokenDeduper] too: set as [Options.DedupToken] of several
// handlers of one process, it lets only one of them run an event at a time. A
// claim in it has no lease and stays until Complete or Release.
type MemoryDeduper struct{ set memdedup.Set }

// Has reports whether id is in the set. A lookup counts as a use.
func (d *MemoryDeduper) Has(id string) bool { return d.set.Has(id) }

// Add records id, in place of the least recently used one when the set is
// full. An empty id is ignored.
func (d *MemoryDeduper) Add(id string) { d.set.Add(id) }

// Claim implements [TokenDeduper]. It never returns an error.
func (d *MemoryDeduper) Claim(_ context.Context, id string) (ClaimState, string, error) {
	state, token := d.set.Claim(id)

	return ClaimState(state), token, nil
}

// Complete implements [TokenDeduper].
func (d *MemoryDeduper) Complete(_ context.Context, id, token string) error {
	return d.set.Complete(id, token)
}

// Release implements [TokenDeduper].
func (d *MemoryDeduper) Release(_ context.Context, id, token string) error {
	return d.set.Release(id, token)
}

// Len returns the number of ids recorded, for diagnostics and metrics.
func (d *MemoryDeduper) Len() int { return d.set.Len() }

// memorySet returns the set of d when d is a [MemoryDeduper], else nil.
func memorySet(d any) *memdedup.Set {
	if m, ok := d.(*MemoryDeduper); ok && m != nil {
		return &m.set
	}

	return nil
}
