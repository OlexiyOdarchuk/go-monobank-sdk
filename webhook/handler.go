package webhook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
)

// DefaultMaxBodyBytes is the cap on webhook body size used when
// [Options.MaxBodyBytes] is not set. Real Mono payloads are tens of
// KB; 1 MiB leaves headroom and guards against OOM when an attacker
// posts a gigabyte body to your webhook URL.
const DefaultMaxBodyBytes = 1 << 20

// dedupAddTimeout bounds [ContextDeduper.Add], [ClaimDeduper.Complete]
// and [ClaimDeduper.Release] after OnEvent. They run detached from the
// request, so a client that hangs up right after OnEvent does not
// cancel the record; the bound keeps a stuck store from holding the
// request (and Mono's 5 s budget) indefinitely.
const dedupAddTimeout = 2 * time.Second

// unrecordedCapacity bounds the in-memory set of keys whose OnEvent
// succeeded but whose DedupContext.Add failed. It only has to bridge
// redeliveries to this process until the store records the key again,
// so a small LRU is enough.
const unrecordedCapacity = 1024

// KeyProvider is anything that knows how to return the bank's current
// public key. [bank.Client] implements it; in tests, plug in a fake.
type KeyProvider interface {
	ServerKey(ctx context.Context) (*bank.ServerKey, error)
}

// Options configures [NewHandler].
type Options struct {
	// Keys is required. The handler calls Keys.ServerKey on the first
	// POST that needs the key (or in [Handler.Warm]) to load the
	// current bank public key, and again whenever an incoming X-Key-Id
	// stops matching the cached one (i.e. Mono rotated the key).
	//
	// Fetches are coalesced (one call for a burst of concurrent
	// requests) and throttled: the next refresh may start 5 s after the
	// last call, whether it succeeded or failed. Each call is bounded
	// by 3 s and is not cancelled when the request that started it goes
	// away; a request stops waiting for it when the request's own
	// context ends.
	Keys KeyProvider

	// OnEvent is required. It receives the verified and parsed
	// payload. If it returns a non-nil error, the handler responds
	// 500 and Mono retries delivery; nil → 200 (ack).
	//
	// A valid signature says that the event comes from monobank. Whether
	// the event concerns you is a separate check, and the handler does
	// not make it: before acting on an event (crediting a balance,
	// marking an order paid), check that Data.AccountID is one of the
	// account or jar ids you expect events for, and return nil without
	// acting on any other.
	//
	// OnEvent runs synchronously inside the HTTP request, and the spec
	// gives the whole response 5 s ("Якщо сервіс користувача не
	// відповість протягом 5с…"). Hand slow work off to a queue.
	OnEvent func(ctx context.Context, event *Response) error

	// OnUnknownType is optional. It is invoked for payloads that
	// pass signature verification but have an unknown "type" (not
	// in the Type* constants). When nil, the handler silently acks
	// with 200. The payload is authentic — its type just is not
	// represented in the SDK yet.
	OnUnknownType func(ctx context.Context, raw []byte)

	// OnError is optional. It is invoked for failures the handler
	// cannot surface through the HTTP response (for example, a
	// key-fetch failure) and for every rejected POST: missing or
	// invalid X-Sign (wrapping [ErrBadSignature] or
	// [ErrBadSignatureEncoding]) and an oversized body
	// (*http.MaxBytesError). The errors never include the body. Use
	// for logging / metrics.
	OnError func(err error)

	// Dedup is optional. When set, the handler consults it before
	// OnEvent and skips duplicates (responding 200 so Mono stops
	// retrying). Without a deduper, an event OnEvent processed
	// successfully but for which the client did not get a 200 in
	// time will be processed twice. Set at most one of Dedup,
	// DedupContext and DedupClaim.
	//
	// For production always use a PERSISTENT deduper (Redis/SQL) —
	// the in-memory [NewMemoryDeduper] loses state on restart and
	// allows a replay attack: an attacker that intercepted a
	// validly signed webhook once can re-send it after your
	// restart, because Mono does not include a freshness token in
	// the payload.
	//
	// Concurrent deliveries of the same transaction id are serialized
	// within this Handler: the second waits for the first to finish,
	// then checks Has again, so OnEvent runs once. If the second
	// request's context ends while it waits, it is answered 503 (and
	// OnError is called), so Mono delivers it again later. This does
	// not extend across processes: with several
	// replicas behind a load balancer, two of them can still receive
	// the same event at once and both run OnEvent. Make OnEvent
	// idempotent, or use DedupClaim, if that matters.
	Dedup Deduper

	// DedupContext is the alternative to Dedup for stores whose calls
	// take a context and can fail (Redis, SQL). Setting both is an
	// error ([ErrDedupConflict]). It is serialized per transaction id
	// in the same way as Dedup.
	//
	// When Has fails, the handler responds 500 without running OnEvent
	// and reports the error to OnError: Mono retries later, which is
	// preferable to risking a second run of a payment event. When Add
	// fails after OnEvent succeeded, the handler still responds 200
	// and reports the error. Add runs on a context that the request
	// ending does not cancel, bounded by 2 s.
	//
	// After a failed Add the handler remembers the key in memory (the
	// last 1024 such keys), so later deliveries of it to this handler,
	// including one already waiting for the first, are acknowledged
	// without running OnEvent. Other processes, and this one after a
	// restart, only see the store and may run OnEvent for it again.
	//
	// The cost of failing closed: Mono retries a personal webhook
	// after 60 s and 600 s and then disables it, so a store outage of
	// roughly 11 minutes or more can switch the webhook off; it then
	// has to be set again (personal.Client.SetWebHook).
	DedupContext ContextDeduper

	// DedupClaim is the alternative to Dedup and DedupContext for
	// several replicas that share one store: checking and recording an
	// id is one atomic Claim, so two replicas that receive the same
	// delivery at once do not both run OnEvent (see [ClaimDeduper]).
	// Setting more than one of the three is an error
	// ([ErrDedupConflict]). Within this handler deliveries are
	// serialized per id as with Dedup.
	//
	// ClaimDone → 200 without OnEvent. ClaimBusy → 503 without OnEvent,
	// so Mono delivers the event again 60 s later, by when the holder
	// has completed or released it or its lease has run out; like any
	// non-200 answer this counts toward the webhook being disabled. A
	// Claim error or an unknown state → 500 without OnEvent. After
	// ClaimAcquired, an OnEvent error (or panic) releases the id and
	// answers 500; a success completes it and answers 200. A failed
	// Complete is reported to OnError, still answered 200, and
	// remembered in memory as for DedupContext; until the lease runs
	// out other replicas see the id as busy. A failed Release is
	// reported to OnError; the id is then busy until its lease runs out.
	DedupClaim ClaimDeduper

	// MaxBodyBytes is the upper bound on the webhook request body.
	// 0 or a negative value falls back to [DefaultMaxBodyBytes]
	// (1 MiB). Real Mono payloads are tens of KB, so the default
	// limit is safe. When exceeded, the handler responds with 413
	// Request Entity Too Large.
	MaxBodyBytes int64
}

// Handler is a ready http.Handler that accepts signed Mono webhooks.
// Behavior:
//
//   - GET /your-path returns 200. Mono pings the URL with a GET on
//     subscription to verify it, and the spec requires "строго HTTP
//     статус-кодом 200". Other methods than GET and POST get 405.
//     Neither needs the bank key.
//   - POST reads the body, rejects a missing X-Sign, loads the bank
//     key if it is not cached yet, verifies X-Sign (calling
//     [KeyProvider.ServerKey] again if X-Key-Id changed), parses the
//     payload and runs OnEvent. Missing or bad signature → 401, but
//     503 for a bad signature under a changed X-Key-Id when the key
//     cannot be refetched yet (below); key unavailable → 503;
//     malformed body → 400; body too large → 413; OnEvent returned an
//     error → 500; otherwise 200.
//
// The key is loaded lazily: [NewHandler] does no network I/O, and the
// first POST that needs the key fetches it (one fetch for concurrent
// first requests, bounded by 3 s, retried no sooner than 5 s after a
// failure). Calling [Handler.Warm] at startup is recommended: it fails
// early when the bank is unreachable, and it keeps the key fetch out of
// the first delivery's 5 s.
//
// When X-Key-Id differs from the cached key's id and the signature does
// not verify, the answer is 401 only after the key was fetched after the
// request arrived; the request that loads the key lazily gets 401
// straight away. Otherwise the handler refetches the key, at most once
// per 5 s. Within 5 s after any key fetch, including [Handler.Warm] and
// a lazy load by an earlier request, and while the key provider fails,
// it cannot, and the answer is 503: Mono delivers the event again after
// 60 s, when a newer key can be fetched. So right after Warm, a request
// with a new X-Key-Id and a wrong signature gets 503, not 401.
//
// Any answer other than 200 within 5 s counts as a failed delivery.
// Per the spec Mono retries after 60 and 600 s, and if the third
// attempt also fails "функція буде вимкнута": the webhook is switched
// off and must be set again (personal.Client.SetWebHook). So every
// non-200 status above, including a 401 for a signature the handler
// cannot verify, moves the subscription toward being disabled.
//
// Mounts on any router: net/http, chi, gin via http.HandlerFunc — it
// is a regular http.Handler. The zero value answers POST with 503;
// build handlers with [NewHandler].
type Handler struct {
	opts         Options
	maxBodyBytes int64
	dedup        ClaimDeduper // from Dedup, DedupContext or DedupClaim; nil if none
	// unrecorded holds ids whose OnEvent succeeded but whose
	// DedupContext.Add or DedupClaim.Complete failed, so this process
	// does not run OnEvent for them again. Nil with Dedup or no deduper.
	unrecorded *MemoryDeduper

	keys keycache.Cache[bank.ServerKey]
	// inflight serializes deliveries that share a transaction id, so
	// the Dedup check, OnEvent and the Dedup record run as a unit.
	inflight keylock.Map
}

// Handler configuration errors.
var (
	// ErrNilKeyProvider indicates that Options.Keys is not set.
	ErrNilKeyProvider = errors.New("webhook.Options.Keys is required")
	// ErrNilOnEvent indicates that Options.OnEvent is not set.
	ErrNilOnEvent = errors.New("webhook.Options.OnEvent is required")
	// ErrDedupConflict indicates that more than one of Options.Dedup,
	// Options.DedupContext and Options.DedupClaim is set.
	ErrDedupConflict = errors.New("webhook.Options: set at most one of Dedup, DedupContext and DedupClaim")
)

// NewHandler validates opts and returns a Handler. It does no network
// I/O: the bank key is fetched on the first POST that needs it. ctx is
// not used and is kept for source compatibility.
//
// Calling [Handler.Warm] right after is recommended: it fails at
// startup when the key cannot be fetched, and it keeps the fetch out of
// the 5 s Mono gives the first delivery:
//
//	h, err := webhook.NewHandler(ctx, opts)
//	if err != nil {
//	    return err
//	}
//	if err := h.Warm(ctx); err != nil {
//	    return err
//	}
func NewHandler(_ context.Context, opts Options) (*Handler, error) {
	if opts.Keys == nil {
		return nil, ErrNilKeyProvider
	}
	if opts.OnEvent == nil {
		return nil, ErrNilOnEvent
	}
	set := 0
	for _, ok := range []bool{opts.Dedup != nil, opts.DedupContext != nil, opts.DedupClaim != nil} {
		if ok {
			set++
		}
	}
	if set > 1 {
		return nil, ErrDedupConflict
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	h := &Handler{opts: opts, maxBodyBytes: maxBody}
	switch {
	case opts.Dedup != nil:
		h.dedup = recordOnly{legacyDeduper{opts.Dedup}}
	case opts.DedupContext != nil:
		h.dedup = recordOnly{opts.DedupContext}
		h.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	case opts.DedupClaim != nil:
		h.dedup = opts.DedupClaim
		h.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	}

	return h, nil
}

// Warm loads the bank key if it is not loaded yet and returns the
// fetch error, if any. It is a no-op once a key is cached. Unlike the
// request path, Warm is not held back by the 5 s pause after a failed
// fetch: it is an explicit call and always tries. Warm usually runs
// at startup, outside any webhook's 5 s budget, so its fetch is bounded
// by ctx's deadline, or by 10 s when ctx has none. A webhook request
// that arrives meanwhile shares the fetch but waits for it no longer
// than 3 s.
func (h *Handler) Warm(ctx context.Context) error {
	if h.opts.Keys == nil {
		return ErrNilKeyProvider
	}
	if err := h.keys.Warm(ctx, h.fetchKey); err != nil {
		return fmt.Errorf("webhook: fetch ServerKey: %w", err)
	}

	return nil
}

// KeyID returns the cached server-key identifier, or "" before the
// key is loaded. Handy for diagnostics/metrics (to see how often the
// key rotates).
func (h *Handler) KeyID() string {
	if k := h.keys.Get(); k != nil {
		return k.ID
	}

	return ""
}

func (h *Handler) fetchKey(ctx context.Context) (*bank.ServerKey, error) {
	return h.opts.Keys.ServerKey(ctx)
}

// ServeHTTP implements http.Handler — the full webhook-ingest logic:
// GET confirmation, POST with verification + parsing + dedup +
// OnEvent.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// Mono pings the URL with GET to verify the subscription.
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodPost:
		// fall through
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Taken before anything else, so a key fetched from here on counts
	// as fetched after this request arrived.
	mark := h.keys.Mark()

	if h.opts.Keys == nil {
		// A Handler{} built without NewHandler has nothing to verify
		// with.
		h.reportError(errors.New("webhook: Handler not initialized, use NewHandler"))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)

		return
	}

	limited := http.MaxBytesReader(w, r.Body, h.maxBodyBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		h.reportError(fmt.Errorf("webhook: rejected delivery: read body: %w", err))
		// MaxBytesReader returns *http.MaxBytesError on overflow.
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}

	// An unsigned request can never verify; reject it before it can
	// cause a key fetch.
	sign := r.Header.Get("X-Sign")
	if sign == "" {
		h.reportError(errors.New("webhook: rejected delivery: missing X-Sign"))
		http.Error(w, "missing signature", http.StatusUnauthorized)

		return
	}

	key, err := h.keys.Load(r.Context(), h.fetchKey)
	if err != nil {
		h.reportError(fmt.Errorf("load ServerKey: %w", err))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)

		return
	}
	incomingKeyID := r.Header.Get("X-Key-Id")
	var rerr error
	if incomingKeyID != "" && incomingKeyID != key.ID {
		// A key fetched after mark, including one loaded just above,
		// is not fetched again.
		rerr = h.keys.Refresh(r.Context(), mark, h.fetchKey)
		if rerr != nil && !errors.Is(rerr, keycache.ErrThrottled) {
			h.reportError(fmt.Errorf("refresh ServerKey on X-Key-Id mismatch: %w", rerr))
		}
		// Another request may have fetched a newer key meanwhile, even
		// when this refresh could not run.
		if k := h.keys.Get(); k != nil {
			key = k
		}
	}

	if verr := Verify(key.PubKey, body, sign); verr != nil {
		if errors.Is(verr, ErrBadSignature) && rerr != nil && incomingKeyID != key.ID {
			h.reportError(fmt.Errorf("webhook: rejected delivery: %w: not rechecked with a newer key: %w", verr, rerr))
			http.Error(w, "key not confirmed, retry later", http.StatusServiceUnavailable)

			return
		}
		h.reportError(fmt.Errorf("webhook: rejected delivery: %w", verr))
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	event, err := Parse(body)
	if errors.Is(err, ErrUnknownType) {
		if h.opts.OnUnknownType != nil {
			h.opts.OnUnknownType(r.Context(), body)
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if err != nil {
		h.reportError(fmt.Errorf("parse webhook: %w", err))
		http.Error(w, "malformed payload", http.StatusBadRequest)
		return
	}

	h.deliver(w, r, event)
}

// deliver runs OnEvent for a verified event, consulting the deduper
// around it. With a deduper, deliveries that share a transaction id
// are serialized within this process: a duplicate that arrives while
// the first is still in OnEvent waits, then sees the id recorded and
// acks without running OnEvent. If the first one's OnEvent failed,
// the duplicate runs it; if only recording the id failed, the
// duplicate still acks without running it (see unrecorded).
func (h *Handler) deliver(w http.ResponseWriter, r *http.Request, event *Response) {
	id := event.Data.Transaction.ID
	dedup := h.dedup
	if id == "" {
		// The spec gives every statement item an id, but nothing
		// guarantees it is non-empty on the wire. Without an ID dedup
		// is a no-op, so every Mono retry of the same body would fire
		// OnEvent again. Warn the caller — they can decide whether to
		// write to a fallback dedup key based on a hash of the body —
		// and continue as for any other event.
		h.reportError(errors.New("webhook: empty Transaction.ID, dedup skipped"))
		dedup = nil
	}
	if dedup == nil {
		if err := h.opts.OnEvent(r.Context(), event); err != nil {
			h.reportError(fmt.Errorf("OnEvent: %w", err))
			// Non-200 → Mono retries (after 60 s and 600 s, then
			// disables the webhook).
			http.Error(w, "callback failed", http.StatusInternalServerError)

			return
		}
		w.WriteHeader(http.StatusOK)

		return
	}

	unlock, err := h.inflight.Lock(r.Context(), id)
	if err != nil {
		h.reportError(fmt.Errorf("wait for a concurrent delivery of the same event: %w", err))
		http.Error(w, "concurrent delivery in progress", http.StatusServiceUnavailable)

		return
	}
	// Deferred so a panicking OnEvent still releases the id.
	defer unlock()
	if h.unrecorded != nil && h.unrecorded.Has(id) {
		// OnEvent already succeeded here; only the store missed it.
		w.WriteHeader(http.StatusOK)

		return
	}
	if !h.claim(w, r, dedup, id) {
		return
	}

	completed := false
	// Deferred so a panicking OnEvent releases the claim too; registered
	// after unlock, so it runs first and a waiter here sees it released.
	defer func() {
		if !completed {
			h.releaseClaim(r.Context(), dedup, id)
		}
	}()
	if err := h.opts.OnEvent(r.Context(), event); err != nil {
		h.reportError(fmt.Errorf("OnEvent: %w", err))
		// Non-200 → Mono retries (after 60 s and 600 s, then disables
		// the webhook). The id is released, not recorded, so the retry
		// runs OnEvent again.
		http.Error(w, "callback failed", http.StatusInternalServerError)

		return
	}
	completed = true
	// OnEvent has run; failing the response now would only make Mono
	// deliver the event again.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), dedupAddTimeout)
	err = dedup.Complete(ctx, id)
	cancel()
	if err != nil {
		h.reportError(fmt.Errorf("webhook: dedup record: %w", err))
		if h.unrecorded != nil {
			h.unrecorded.Add(id)
		}
	}
	w.WriteHeader(http.StatusOK)
}

// claim claims id in dedup. It returns true when the caller now holds
// the id and runs OnEvent; otherwise it has answered the request.
func (h *Handler) claim(w http.ResponseWriter, r *http.Request, dedup ClaimDeduper, id string) bool {
	st, err := dedup.Claim(r.Context(), id)
	if err != nil {
		// Fail closed: a retry from Mono later is better than a second
		// run of a payment event.
		h.reportError(fmt.Errorf("webhook: dedup check: %w", err))
		http.Error(w, "dedup check failed", http.StatusInternalServerError)

		return false
	}
	switch st {
	case ClaimAcquired:
		return true
	case ClaimDone:
		w.WriteHeader(http.StatusOK)
	case ClaimBusy:
		h.reportError(errors.New("webhook: delivery is being processed elsewhere"))
		http.Error(w, "delivery in progress", http.StatusServiceUnavailable)
	default:
		h.reportError(fmt.Errorf("webhook: dedup check: unknown claim state %d", st))
		http.Error(w, "dedup check failed", http.StatusInternalServerError)
	}

	return false
}

// releaseClaim drops a claim whose OnEvent did not succeed, detached
// from the request like Complete.
func (h *Handler) releaseClaim(ctx context.Context, dedup ClaimDeduper, id string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dedupAddTimeout)
	defer cancel()
	if err := dedup.Release(ctx, id); err != nil {
		h.reportError(fmt.Errorf("webhook: dedup release: %w", err))
	}
}

func (h *Handler) reportError(err error) {
	if h.opts.OnError != nil {
		h.opts.OnError(err)
	}
}
