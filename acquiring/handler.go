package acquiring

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/apphook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/dedupclaim"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keyfetch"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/memdedup"
)

// DefaultMaxBodyBytes caps the webhook body when
// [WebhookHandlerOptions.MaxBodyBytes] is unset. Real acquiring
// payloads are a few KB; 1 MiB leaves ample headroom and guards
// against an attacker posting a giant body to the public webhook URL.
const DefaultMaxBodyBytes = 1 << 20

// dedupAddTimeout bounds [ContextDeduper.Add], [ClaimDeduper.Complete]
// and [ClaimDeduper.Release] after OnEvent. They run detached from the
// request, so a client that hangs up right after OnEvent does not
// cancel the record; the bound keeps a stuck store from holding the
// request indefinitely.
const dedupAddTimeout = dedupclaim.Timeout

// defaultEventTimeout is [WebhookHandlerOptions.EventTimeout] when it
// is not set.
const defaultEventTimeout = 30 * time.Second

// unrecordedCapacity bounds the in-memory set of keys whose OnEvent
// succeeded but whose DedupContext.Add, DedupClaim.Complete or
// DedupToken.Complete failed. This process does not try to record such a key
// again while it is in the set: a repeat is answered from memory, without
// asking the store. A full set forgets the least recently used key.
const unrecordedCapacity = 1024

// repeatWindow is how long a repeat of a delivery is expected at most. The docs
// name no time.
const repeatWindow = 20 * time.Minute

// PubKeyProvider is anything that can return the merchant's current
// acquiring public key (the response of GET /api/merchant/pubkey).
// *[Client] implements it; tests can plug in a fake.
type PubKeyProvider interface {
	PubKey(ctx context.Context) (*ServerKey, error)
}

// WebhookHandlerOptions configures [NewWebhookHandler].
type WebhookHandlerOptions struct {
	// Keys is required. The handler calls Keys.PubKey on the first
	// POST that needs the key (or in [WebhookHandler.Warm]) to load and
	// parse the current key, and again (throttled) whenever a signature
	// fails to verify — the documented way to pick up a rotated key.
	//
	// Fetches are coalesced (one call for a burst of concurrent requests) and
	// throttled: the next refresh may start 30 s after a successful call and
	// 5 s after a failed one. A request waits for a call until 3 s after it
	// arrived, or until its own context ends, and is then answered 503; the
	// call goes on, for up to 45 s, and its key serves the next delivery.
	// These calls do not wait for a slot of the client's rate limiter
	// (monobank.WithRateLimiter) and do not take one, their retries included;
	// a direct call of the client does.
	Keys PubKeyProvider

	// OnEvent is required. It receives the verified, parsed invoice
	// state (the same shape as [Client.InvoiceStatus]). Returning a
	// non-nil error makes the handler respond 500 so Mono delivers the
	// event again (a few times at most, see [WebhookHandler]); nil →
	// 200 (ack).
	// Events may arrive out of order — compare modifiedDate with what
	// you stored before applying a state (see [ParseWebhook]).
	// Within this handler the events of one invoice run OnEvent one at a
	// time, so reading the stored modifiedDate and writing the new state
	// cannot mix two of them. That orders nothing (the later state can still
	// run first), and other processes do not see it, so the comparison is
	// still yours, in the database if there are several processes. An event
	// waits for another of its invoice until 3 s after it arrived, or until its
	// request ends, and is then answered 503; other invoices do not wait.
	//
	// It gets only an event with an invoiceId, a status, an amount and a
	// ccy; see OnUnparsed.
	// Before you take an order for paid, compare the event's InvoiceID with
	// the one your own [Client.CreateInvoice] returned for that order, and
	// its Amount and Currency with those of that invoice. An equal Reference
	// is not enough. For an invoice in EUR or USD they may not be: monobank is
	// reported to settle it in hryvnias, so the event may be in UAH. That was
	// said in monobank's developer chat (noted 2026-12-17), and the specs do
	// not say it. Give such an event to a person, or compare it with the sum
	// in hryvnias you expect; do not take it for the wrong invoice.
	// Its context does not end when the request does; see EventTimeout.
	OnEvent func(ctx context.Context, inv *InvoiceStatusResponse) error

	// OnUnparsed is optional. It receives a signed event that OnEvent would
	// get wrong or not at all: one [ParseWebhook] refuses, such as one with a
	// key that its object has twice at any depth, or one without an
	// invoiceId, a status, an amount or a ccy, or with a refund without a
	// status (see [UnparsedWebhook]). A body of another kind, such as one for a subscription's address, has no
	// invoiceId either. A nil error → 200: the event does not come again, so
	// store its Body first. An error → 500, and Mono delivers the event
	// again.
	//
	// When OnUnparsed is not set, the answer is 400 and OnError receives an
	// error wrapping [ErrWebhookUnparsed] whose text is
	// [UnparsedWebhook.Message]. Mono then repeats the event a few times (see
	// [WebhookHandler]) and gives up; read the invoice's state with
	// [Client.InvoiceStatus]. The docs do not say that failed deliveries
	// switch the webhook off. Set at least one of OnUnparsed and OnError:
	// without both such an event leaves no trace.
	//
	// It runs as OnEvent does: on the context of EventTimeout, with the
	// deduper around it. The deduper's key is "sha256:" and the hex SHA-256
	// of the body.
	OnUnparsed func(ctx context.Context, u *UnparsedWebhook) error

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// it gets the request; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// EventTimeout bounds OnEvent. 0 or a negative value means 30 s.
	//
	// OnEvent's context keeps the request's values but does not end when the
	// request does, so a database write in OnEvent still finishes, and is
	// recorded by the deduper, when Mono stops waiting for the answer or the
	// connection drops. [ClaimDeduper] says how long its lease has to be. The
	// timeout only ends the context: an OnEvent that ignores ctx runs on.
	//
	// The time before OnEvent is not part of it: up to 3 s after the
	// delivery arrived for the wait for the bank's key and for another
	// delivery of its invoice (see OnEvent), then 2 s for the deduper's
	// check (Has or Claim). When one of them takes longer, the answer is
	// 503. The deduper's record gets 2 s after OnEvent.
	//
	// Mono does not say when it redelivers. With Dedup, DedupContext or
	// the default deduper on several replicas, a redelivery to another
	// replica can run OnEvent alongside the first for up to EventTimeout;
	// only DedupClaim prevents that.
	//
	// The handler answers after OnEvent returns. When the program stops,
	// call http.Server.Shutdown and then [WebhookHandler.WaitForHandlers],
	// with a context that lasts 10 s longer than EventTimeout, to let
	// deliveries finish; a server WriteTimeout or Mono hanging up only means
	// the answer does not arrive.
	EventTimeout time.Duration

	// Dedup is optional. The handler skips deliveries whose body was
	// already processed for the same invoice (see [Deduper] for the
	// key), acking 200 so Mono stops retrying. Set at most one of
	// Dedup, DedupContext, DedupClaim and DedupToken.
	//
	// With none of them the handler uses its own [NewMemoryDeduper] with
	// the default capacity of 100 000 keys. That memory belongs to this
	// handler in this process: other processes do not see it, and it
	// loses state on restart, which re-opens the replay window. Use a
	// PERSISTENT deduper in production. NoDedup turns deduplication off.
	//
	// Concurrent deliveries of one invoice are serialized
	// within this WebhookHandler (see OnEvent): the second waits for the
	// first to finish, then checks Has, so OnEvent runs once for a repeat.
	// 3 s after the second arrived, or when its request's context ends, it is
	// answered 503 (and OnError is called), so Mono delivers it again later. This does not
	// extend across processes: with several replicas, two of them can still
	// receive the same event at once and both run OnEvent. Make OnEvent
	// idempotent, or use DedupClaim, if that matters.
	Dedup Deduper

	// DedupContext is the alternative to Dedup for stores whose calls
	// take a context and can fail (Redis, SQL). Setting both is an
	// error ([ErrDedupConflict]). It is serialized per invoice in the
	// same way as Dedup.
	//
	// When Has fails, the handler responds 503 without running OnEvent
	// and reports the error to OnError: Mono retries later, which is
	// preferable to risking a second run of a payment event. The status
	// is 503 and not 500 because the failure is temporary: nothing is
	// wrong with the event, only the store cannot answer now. When Add
	// fails after OnEvent succeeded, the handler still responds 200
	// and reports the error. Has and Add each run on a context that the
	// request ending does not cancel, bounded by 2 s: a Has that takes
	// longer has failed.
	//
	// After a failed Add the handler remembers the key in memory (the
	// last 1024 such keys), so later deliveries of it to this handler,
	// including one already waiting for the first, are acknowledged
	// without running OnEvent. Other processes, and this one after a
	// restart, only see the store and may run OnEvent for it again.
	//
	// The cost of failing closed: Mono redelivers an acquiring webhook
	// only a few times (see [WebhookHandler]) and then stops, so a
	// store outage that outlasts those redeliveries loses the delivery;
	// reconcile with [Client.InvoiceStatus] afterwards.
	DedupContext ContextDeduper

	// DedupClaim is the alternative to Dedup and DedupContext for
	// several replicas that share one store: checking and recording a
	// key is one atomic Claim, so two replicas that receive the same
	// delivery at once do not both run OnEvent (see [ClaimDeduper]).
	// Setting more than one of the three is an error
	// ([ErrDedupConflict]). Within this handler deliveries are
	// serialized per invoice as with Dedup.
	//
	// ClaimDone → 200 without OnEvent. ClaimBusy → 503 without OnEvent,
	// so Mono delivers the body again later, by when the holder has
	// completed or released it or its lease has run out. A Claim error
	// → 503 without OnEvent, as a failed Has of DedupContext; an unknown
	// state, a mistake in the ClaimDeduper that waiting does not mend →
	// 500 without OnEvent. After ClaimAcquired,
	// an OnEvent error releases the key and answers 500; a panic
	// releases the key and then propagates as a panic of the handler
	// (net/http aborts the response: the connection on HTTP/1.x, the
	// stream on HTTP/2); a success completes it and answers 200. A failed
	// Complete is reported to OnError, still answered 200, and
	// remembered in memory as for DedupContext; until the lease runs out
	// other replicas see the key as busy. A failed Release is reported to
	// OnError; the key is then busy until its lease runs out.
	DedupClaim ClaimDeduper

	// DedupToken is DedupClaim for a store that can tell one claim of a key
	// from another: Complete and Release get the token that Claim returned, so
	// a claim that expired and now belongs to another replica stays as it is
	// (see [TokenDeduper]). The answers are those of DedupClaim. Set at most
	// one of the four.
	DedupToken TokenDeduper

	// NoDedup turns deduplication off, for an application whose OnEvent
	// recognises repeats itself: every delivery that verifies runs
	// OnEvent, and none is remembered. Events of one invoice still run one
	// at a time. Setting it together with a deduper is an error
	// ([ErrDedupConflict]).
	NoDedup bool

	// MaxAge, when > 0, makes the handler ignore an event whose
	// modifiedDate is older than MaxAge: it is answered 200, reported to
	// OnError ([ErrWebhookStale]) and given to neither the deduper nor a
	// function of yours. An error answer would only bring the same state
	// again. An event without a modifiedDate that can be read, or with one in
	// year 1, which is no date, is not ignored: it goes to OnEvent, and OnError is told
	// ([ErrWebhookNoTimestamp]). Zero, the default, disables the check and
	// is recommended.
	//
	// modifiedDate is when the invoice last changed, not when the
	// webhook was sent, so a genuine delivery that arrives late (an
	// outage on either side) is ignored too and does not come again: read
	// the invoice's state with [Client.InvoiceStatus] when OnError reports
	// one. A repeated body is handled by Dedup and by ordering on
	// modifiedDate in OnEvent, not by this check.
	MaxAge time.Duration

	// OnError is optional. It receives failures the handler cannot
	// surface in the HTTP response (key-fetch failure, a deduper that
	// failed), every rejected POST: missing or invalid X-Sign (wrapping
	// [ErrBadSignature] or [ErrBadSignatureEncoding]) and an oversized body
	// (*http.MaxBytesError), a signed event that cannot be read when
	// OnUnparsed is not set ([ErrWebhookUnparsed]), and a stale or undated
	// event when MaxAge is set ([ErrWebhookStale], [ErrWebhookNoTimestamp]).
	// The errors never include the body. Use for logging and metrics.
	//
	// It also hears when a function of the application panics; the panic then
	// goes on to net/http, which gives no answer, so the delivery counts as
	// failed. A panic of OnError itself is swallowed and changes no answer.
	OnError func(err error)

	// MaxBodyBytes bounds the request body. 0 or negative falls back
	// to [DefaultMaxBodyBytes]. On overflow the handler responds 413.
	MaxBodyBytes int64
}

// WebhookHandler is a ready http.Handler for acquiring webhooks.
//
//   - Other methods than POST get 405 with Allow, GET included: the
//     acquiring docs describe no check of the webhook URL.
//   - POST checks the form of X-Sign first: a missing one, or one that is
//     not base64 of DER, → 401, whatever the body is. An answer given
//     before the body is read closes the connection.
//   - Then it reads the body (size-capped), loads the merchant key if it is not cached yet, verifies X-Sign
//     (refetching the key once, throttled, if the first verify
//     fails), optionally checks the age, parses the invoice
//     state, filters duplicates via the deduper, and runs OnEvent.
//     Bad signature → 401, or 503 when the
//     key cannot be refetched yet (below); key unavailable → 503; a
//     body that did not arrive whole or in time → 408; oversized body →
//     413, at once when Content-Length says so; older than
//     [WebhookHandlerOptions.MaxAge] → 200 without OnEvent; OnEvent
//     error → 500; otherwise 200.
//   - A signed event that cannot be read, or without an invoiceId, a
//     status, an amount or a ccy, or with a refund without a status, goes to
//     [WebhookHandlerOptions.OnUnparsed] in place of OnEvent: 200, or 500
//     when it returns an error; 400 when OnUnparsed is not set.
//   - Nothing but [WebhookHandlerOptions.OnError] is called, asked or
//     queued for before the signature is verified.
//   - A delivery already processed → 200 without OnEvent. The handler
//     deduplicates by default, in the memory of this process
//     ([WebhookHandlerOptions.Dedup]; [WebhookHandlerOptions.NoDedup]
//     turns it off). A deduper that cannot be asked, or a delivery held
//     by another replica ([ClaimBusy]) → 503.
//
// A bad signature is answered 401 only after it failed against a key
// fetched after the request arrived; the request that loads the key
// lazily gets 401 straight away. Otherwise the handler refetches the
// key, at most once per 30 s. Within 30 s after a key was fetched, including
// [WebhookHandler.Warm] and a lazy load by an earlier request, and
// while the key provider fails, it cannot, and a bad signature is
// answered 503: Mono delivers the body again later, when a newer key
// can be fetched. So right after Warm, a request with a wrong
// signature gets 503, not 401.
//
// The key is loaded lazily: [NewWebhookHandler] does no network I/O, and the
// first POST that needs the key fetches it (one fetch for concurrent first
// requests, each waiting until 3 s after it arrived, retried no sooner than
// 5 s after a failure). Calling [WebhookHandler.Warm] at startup is
// recommended: it fails early when the key cannot be fetched, and it keeps the
// key fetch out of the first delivery.
//
// Mono redelivers the same body after any non-200 answer. Its docs say
// "up to 3" on one page and "up to 3 retries" on another and give no
// timing, so do not rely on a particular number or schedule.
//
// It is a plain http.Handler — mount it on net/http, chi, gin, etc.
// The zero value answers POST with 503; build handlers with
// [NewWebhookHandler].
type WebhookHandler struct {
	opts         WebhookHandlerOptions
	maxBodyBytes int64
	dedup        TokenDeduper // from the options or the default; nil with NoDedup
	// unrecorded holds keys whose OnEvent succeeded but whose
	// DedupContext.Add, DedupClaim.Complete or DedupToken.Complete failed, so
	// this process does not run OnEvent for them again. Nil with Dedup, the
	// default deduper and NoDedup, which cannot fail.
	unrecorded   *MemoryDeduper
	eventTimeout time.Duration

	keys keycache.Cache[ecdsa.PublicKey]
	// inflight serializes the deliveries of one invoice, so the Dedup check,
	// OnEvent and the Dedup record run as a unit, and two states of an
	// invoice do not run at once.
	inflight keylock.Map
	// running counts the verified deliveries, for WaitForHandlers.
	running inprogress.Counter
	// memory is the set of the deduper when that is a MemoryDeduper.
	memory *memdedup.Set
}

// errNotRechecked marks a signature that failed against the cached key
// and could not be checked against one fetched after the request
// arrived.
var errNotRechecked = errors.New("not rechecked with a newer key")

// WebhookHandler configuration errors.
var (
	// ErrNilKeyProvider indicates that Options.Keys is not set.
	ErrNilKeyProvider = errors.New("acquiring: WebhookHandlerOptions.Keys is required")
	// ErrNilOnEvent indicates that Options.OnEvent is not set.
	ErrNilOnEvent = errors.New("acquiring: WebhookHandlerOptions.OnEvent is required")
	// ErrDedupConflict indicates that more than one of Options.Dedup,
	// Options.DedupContext, Options.DedupClaim, Options.DedupToken and
	// Options.NoDedup is set.
	ErrDedupConflict = errors.New("acquiring: WebhookHandlerOptions: set at most one of Dedup, DedupContext, DedupClaim, DedupToken and NoDedup")
)

// NewWebhookHandler validates opts and returns a WebhookHandler. It
// does no network I/O: the merchant key is fetched on the first POST
// that needs it. ctx is not used and is kept for source compatibility.
//
// Calling [WebhookHandler.Warm] right after is recommended: it fails
// at startup when the key cannot be fetched, and it keeps the fetch
// out of the first delivery:
//
//	h, err := acquiring.NewWebhookHandler(ctx, opts)
//	if err != nil {
//	    return err
//	}
//	if err := h.Warm(ctx); err != nil {
//	    return err
//	}
func NewWebhookHandler(_ context.Context, opts WebhookHandlerOptions) (*WebhookHandler, error) {
	if opts.Keys == nil {
		return nil, ErrNilKeyProvider
	}
	if opts.OnEvent == nil {
		return nil, ErrNilOnEvent
	}
	set := 0
	for _, ok := range []bool{opts.Dedup != nil, opts.DedupContext != nil, opts.DedupClaim != nil, opts.DedupToken != nil, opts.NoDedup} {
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
	h := &WebhookHandler{opts: opts, maxBodyBytes: maxBody, eventTimeout: opts.EventTimeout}
	switch {
	case opts.Dedup != nil:
		h.dedup = recordOnly{legacyDeduper{opts.Dedup}}
		h.memory = memorySet(opts.Dedup)
	case opts.DedupContext != nil:
		h.dedup = recordOnly{opts.DedupContext}
		h.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	case opts.DedupClaim != nil:
		h.dedup = untokened{opts.DedupClaim}
		h.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	case opts.DedupToken != nil:
		h.dedup = opts.DedupToken
		h.memory = memorySet(opts.DedupToken)
		h.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	case !opts.NoDedup:
		own := NewMemoryDeduper(0)
		h.dedup = recordOnly{legacyDeduper{own}}
		h.memory = memorySet(own)
	}
	if h.memory != nil {
		h.memory.Watch(repeatWindow)
	}

	return h, nil
}

// eventContext returns the context for OnEvent:
// it keeps the request's values, but not its cancellation, so a dropped
// connection does not stop an event halfway through.
func (h *WebhookHandler) eventContext(r *http.Request) (context.Context, context.CancelFunc) {
	d := h.eventTimeout
	if d <= 0 {
		d = defaultEventTimeout
	}

	return context.WithTimeout(context.WithoutCancel(r.Context()), d)
}

// Warm loads the merchant key if it is not loaded yet and returns the
// fetch error, if any. It is a no-op once a key is cached. Unlike the
// request path, Warm is not held back by the 5 s pause after a failed
// fetch: it is an explicit call and always tries. Warm usually runs
// at startup, outside any webhook request, so it waits
// until ctx's deadline, or 10 s when ctx has none. The fetch goes on after
// that, for up to 45 s, and still loads the key. A webhook request that
// arrives meanwhile shares the fetch but waits for it no longer than 3 s.
func (h *WebhookHandler) Warm(ctx context.Context) error {
	if h.opts.Keys == nil {
		return ErrNilKeyProvider
	}
	if err := h.keys.Warm(ctx, h.fetchKey); err != nil {
		return fmt.Errorf("acquiring: fetch PubKey: %w", err)
	}

	return nil
}

func (h *WebhookHandler) fetchKey(ctx context.Context) (*ecdsa.PublicKey, error) {
	sk, err := h.opts.Keys.PubKey(keyfetch.With(ctx))
	if err != nil {
		return nil, err
	}

	return sk.Public()
}

func (h *WebhookHandler) currentKey() *ecdsa.PublicKey {
	return h.keys.Get()
}

// WaitForHandlers waits until the deliveries this handler is processing are
// finished or ctx ends. Call it when the program stops, after
// http.Server.Shutdown: over HTTP/2 Shutdown does not wait for a handler
// whose connection the bank has closed, and the program would end while
// OnEvent runs. Give both a context that lasts 10 s longer than
// EventTimeout.
//
// A delivery counts from the moment its signature is verified until
// OnEvent has returned, or panicked, and the result is recorded; one that
// waits for another counts too. WaitForHandlers stops nothing: a delivery
// that arrives meanwhile is processed and waited for as well. A report of
// undocumented API behaviour (see package undocumented) is not a delivery and
// is not waited for.
//
// If ctx ends first, the error wraps ctx.Err() and says how many deliveries
// are still being processed.
func (h *WebhookHandler) WaitForHandlers(ctx context.Context) error {
	return h.running.Wait(ctx, "acquiring")
}

// ServeHTTP implements http.Handler.
func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reader := bodyread.Begin(w, r, h.opts.BodyTimeout)
	apphook.Serve(h.opts.OnError, "acquiring", func() { h.serve(w, r, reader) })
}

func (h *WebhookHandler) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}

	// Taken before anything else, so a key fetched from here on counts
	// as fetched after this request arrived.
	mark := h.keys.Mark()
	// The start of the 3 s for every wait of this delivery.
	arrived := time.Now()

	if h.opts.Keys == nil {
		// A WebhookHandler{} built without NewWebhookHandler has
		// nothing to verify with.
		h.reportError(errors.New("acquiring: WebhookHandler not initialized, use NewWebhookHandler"))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)

		return
	}

	// A request without a signature, or with one that no key can verify, is
	// refused before its body is read and a key is fetched.
	xSign := r.Header.Get("X-Sign")
	if xSign == "" {
		h.reportError(errors.New("acquiring: rejected delivery: missing X-Sign"))
		http.Error(w, "missing signature", http.StatusUnauthorized)

		return
	}
	if _, serr := decodeSignature(xSign); serr != nil {
		h.reportError(fmt.Errorf("rejected delivery: %w", serr))
		http.Error(w, "bad signature", http.StatusUnauthorized)

		return
	}

	body, err := reader.Read(h.maxBodyBytes)
	if err != nil {
		h.reportError(fmt.Errorf("acquiring: rejected delivery: %w", err))
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		// 408, and not 400: the body can arrive whole the next time.
		http.Error(w, "read body", http.StatusRequestTimeout)
		return
	}

	key, err := h.keys.Load(r.Context(), arrived, h.fetchKey)
	if err != nil {
		h.reportError(fmt.Errorf("acquiring: load PubKey: %w", err))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)

		return
	}

	if verr := h.verify(r.Context(), mark, arrived, key, body, xSign); verr != nil {
		// verr already names the package.
		h.reportError(fmt.Errorf("rejected delivery: %w", verr))
		if errors.Is(verr, errNotRechecked) {
			http.Error(w, "key not confirmed, retry later", http.StatusServiceUnavailable)

			return
		}
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	defer h.running.Begin()()
	h.handle(w, r, body, arrived)
}

// handle answers a verified delivery.
func (h *WebhookHandler) handle(w http.ResponseWriter, r *http.Request, body []byte, arrived time.Time) {
	age := h.checkAge(body)
	if errors.Is(age, ErrWebhookStale) {
		// 200: an error answer would only bring the same state again, no
		// younger.
		h.reportError(fmt.Errorf("ignored delivery: %w", age))
		w.WriteHeader(http.StatusOK)

		return
	}
	inv, reason := readWebhookEvent(body)
	if inv == nil {
		u, seen := &UnparsedWebhook{Body: body, Reason: reason}, h.delivered(r, body).Unparsed()
		if h.opts.OnUnparsed == nil {
			// Not acknowledged, as nobody has the event.
			seen.Serve(w, func(w http.ResponseWriter) {
				h.reportError(u.err())
				http.Error(w, "malformed payload", http.StatusBadRequest)
			})

			return
		}
		key := unparsedKey(body)
		seen.Serve(w, func(w http.ResponseWriter) {
			h.deliver(w, r, arrived, key, key, "OnUnparsed", func(ctx context.Context) error { return h.opts.OnUnparsed(ctx, u) })
		})

		return
	}
	if age != nil {
		// The signature covers the body, so a date cannot have been taken
		// out of it on the way: the bank sent the event like this.
		h.reportError(fmt.Errorf("age not checked: %w", age))
	}
	h.delivered(r, body).Values(*inv).Serve(w, func(w http.ResponseWriter) {
		h.deliver(w, r, arrived, inv.InvoiceID, deliveryKey(inv.InvoiceID, body), "OnEvent",
			func(ctx context.Context) error { return h.opts.OnEvent(ctx, inv) })
	})
}

// checkAge compares modifiedDate of a verified body with MaxAge. The error
// is ErrWebhookStale or ErrWebhookNoTimestamp itself, without a value from
// the body.
func (h *WebhookHandler) checkAge(body []byte) error {
	if h.opts.MaxAge <= 0 {
		return nil
	}
	modified, err := bodyModifiedDate(body)
	switch {
	case err != nil:
		return ErrWebhookNoTimestamp
	case time.Since(modified) > h.opts.MaxAge:
		return ErrWebhookStale
	}

	return nil
}

// deliver runs the caller's function run (called name in errors) for a
// verified delivery, one at a time per lockKey, consulting the deduper
// around it; dkey is the delivery's own key. lockKey is the invoice's id:
// the docs tell the shop to compare modifiedDate with what it stored, a
// read and a write that two states of one invoice must not do at once. The
// lock orders nothing, and other processes do not see it.
//
// A duplicate that waited for the first sees the key recorded and acks
// without running OnEvent. If the first one's OnEvent failed, the duplicate
// runs it; if only recording the key failed, the duplicate still acks
// without running it (see unrecorded). Across processes, only a
// [ClaimDeduper] keeps two deliveries from both running it.
//
// Waiting for the lock ends 3 s after the delivery arrived, or with the
// request's context, so a delivery Mono gave up on stops waiting. From the
// deduper's check on nothing ends with the request: once a delivery holds the
// key, a dropped connection cannot leave it claimed but neither completed nor
// released.
func (h *WebhookHandler) deliver(w http.ResponseWriter, r *http.Request, arrived time.Time, lockKey, dkey, name string,
	run func(ctx context.Context) error,
) {
	dedup := h.dedup
	unlock, err := h.inflight.LockWithin(r.Context(), lockKey, keylock.Left(arrived))
	if err != nil {
		h.reportError(fmt.Errorf("acquiring: wait for a concurrent delivery of the same invoice: %w", err))
		http.Error(w, "concurrent delivery in progress", http.StatusServiceUnavailable)

		return
	}
	// Deferred so a panicking OnEvent still releases the key.
	defer unlock()
	if dedup == nil {
		ctx, cancel := h.eventContext(r)
		defer cancel()
		if err := run(ctx); err != nil {
			h.reportError(fmt.Errorf("%s: %w", name, err))
			// 5xx → Mono retries.
			http.Error(w, "callback failed", http.StatusInternalServerError)

			return
		}
		w.WriteHeader(http.StatusOK)

		return
	}
	if h.unrecorded != nil && h.unrecorded.Has(dkey) {
		// OnEvent already succeeded here; only the store missed it.
		w.WriteHeader(http.StatusOK)

		return
	}
	token, acquired := h.claim(r.Context(), w, dedup, dkey)
	if !acquired {
		return
	}

	completed := false
	// Deferred so a panicking OnEvent releases the claim too; registered
	// after unlock, so it runs first and a waiter here sees it released.
	defer func() {
		if !completed {
			h.releaseClaim(r.Context(), dedup, dkey, token)
		}
	}()
	// Made here, so OnEvent has all of EventTimeout.
	ctx, cancel := h.eventContext(r)
	defer cancel()
	if err = run(ctx); err != nil {
		h.reportError(fmt.Errorf("%s: %w", name, err))
		// 5xx → Mono retries; the key is released, not recorded, so the
		// retry runs OnEvent again.
		http.Error(w, "callback failed", http.StatusInternalServerError)

		return
	}
	completed = true
	// OnEvent has run; failing the response now would only make Mono
	// deliver the event again. Complete gets its own bound, not what is
	// left of EventTimeout, so an OnEvent that used it up is recorded.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), dedupAddTimeout)
	err = dedup.Complete(rctx, dkey, token)
	rcancel()
	if err != nil {
		// The key is kept before the report, in case OnError panics.
		if h.unrecorded != nil {
			h.unrecorded.Add(dkey)
		}
		h.reportError(fmt.Errorf("acquiring: dedup record: %w", err))
	}
	h.reportForgotten()
	w.WriteHeader(http.StatusOK)
}

// claim claims key in dedup. acquired is true when the caller now holds
// the key and runs OnEvent; otherwise it has answered the request.
func (h *WebhookHandler) claim(ctx context.Context, w http.ResponseWriter, dedup TokenDeduper, key string,
) (token string, acquired bool) {
	st, token, err := dedupclaim.Claim(ctx, dedup, key)
	if err != nil {
		// Fail closed: a retry from Mono later is better than a second run of a
		// payment event. 503, because a store that cannot answer now is a
		// temporary failure.
		h.reportError(fmt.Errorf("acquiring: dedup check: %w", err))
		http.Error(w, "dedup check failed", http.StatusServiceUnavailable)

		return "", false
	}
	switch st {
	case ClaimAcquired:
		return token, true
	case ClaimDone:
		w.WriteHeader(http.StatusOK)
	case ClaimBusy:
		h.reportError(errors.New("acquiring: delivery is being processed elsewhere"))
		http.Error(w, "delivery in progress", http.StatusServiceUnavailable)
	default:
		h.reportError(fmt.Errorf("acquiring: dedup check: unknown claim state %d", st))
		http.Error(w, "dedup check failed", http.StatusInternalServerError)
	}

	return "", false
}

// releaseClaim drops a claim whose OnEvent did not succeed, with its
// own bound like Complete, so a timed-out OnEvent is still released.
func (h *WebhookHandler) releaseClaim(ctx context.Context, dedup TokenDeduper, key, token string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dedupAddTimeout)
	defer cancel()
	if err := dedup.Release(ctx, key, token); err != nil {
		h.reportError(fmt.Errorf("acquiring: dedup release: %w", err))
	}
}

// verify checks the signature against the cached key; on failure it
// refetches the key once (throttled) and retries — the docs advise
// requesting a new key when verification with the current one stops
// working. A key fetched after mark (by this request's lazy load or by
// another request) is not fetched again. A bad signature that could not
// be checked against such a key wraps errNotRechecked.
func (h *WebhookHandler) verify(ctx context.Context, mark uint64, arrived time.Time, key *ecdsa.PublicKey,
	body []byte, xSign string,
) error {
	err := VerifyWebhook(key, body, xSign)
	if errors.Is(err, ErrBadSignature) {
		rerr := h.keys.Refresh(ctx, mark, arrived, h.fetchKey)
		if rerr != nil && !errors.Is(rerr, keycache.ErrThrottled) {
			h.reportError(fmt.Errorf("refresh PubKey after bad signature: %w", rerr))
		}
		// Another request may have fetched a newer key meanwhile, even
		// when this refresh could not run.
		if k := h.currentKey(); k != nil && k != key {
			err = VerifyWebhook(k, body, xSign)
		}
		if errors.Is(err, ErrBadSignature) && rerr != nil {
			return fmt.Errorf("%w: %w: %w", err, errNotRechecked, rerr)
		}
	}

	return err
}

func (h *WebhookHandler) reportError(err error) {
	apphook.Report(h.opts.OnError, err)
}

// reportForgotten tells OnError when the MemoryDeduper forgot a key that a
// repeat may still need.
func (h *WebhookHandler) reportForgotten() {
	if h.memory != nil && h.memory.ForgotTooEarly() {
		h.reportError(errors.New("acquiring: the in-memory deduper is full and forgot a key used less than 20 minutes ago, " +
			"so a repeat of that event would run again: raise the capacity of NewMemoryDeduper or use a store"))
	}
}
