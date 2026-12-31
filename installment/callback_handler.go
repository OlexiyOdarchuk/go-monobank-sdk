package installment

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/apphook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/dedupclaim"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/memdedup"
)

// DefaultCallbackMaxBodyBytes caps the callback body when
// [CallbackHandlerOptions.MaxBodyBytes] is not set. A callback is three
// short fields; 1 MiB is the cap of the SDK's other handlers.
const DefaultCallbackMaxBodyBytes = 1 << 20

// defaultCallbackEventTimeout is [CallbackHandlerOptions.EventTimeout]
// when it is not set, the same as in the SDK's other handlers.
const defaultCallbackEventTimeout = 30 * time.Second

// dedupAddTimeout bounds [ContextDeduper.Add], [ClaimDeduper.Complete]
// and [ClaimDeduper.Release] after OnEvent. They run detached from the
// request, so a client that hangs up right after OnEvent does not
// cancel the record; the bound keeps a stuck store from holding the
// request indefinitely.
const dedupAddTimeout = dedupclaim.Timeout

// unrecordedCapacity bounds the in-memory set of keys whose OnEvent
// succeeded but whose DedupContext.Add, DedupClaim.Complete or
// DedupToken.Complete failed. This process does not try to record such a key
// again while it is in the set: a repeat is answered from memory, without
// asking the store. A full set forgets the least recently used key.
const unrecordedCapacity = 1024

// CallbackHandler configuration errors.
var (
	// ErrNilClient indicates that CallbackHandlerOptions.Client is not
	// set.
	ErrNilClient = errors.New("installment: CallbackHandlerOptions.Client is required")
	// ErrNilOnEvent indicates that CallbackHandlerOptions.OnEvent is not
	// set.
	ErrNilOnEvent = errors.New("installment: CallbackHandlerOptions.OnEvent is required")
	// ErrDedupConflict indicates that more than one of
	// CallbackHandlerOptions.Dedup, DedupContext, DedupClaim and NoDedup
	// is set.
	ErrDedupConflict = errors.New("installment: CallbackHandlerOptions: set at most one of Dedup, DedupContext, DedupClaim, DedupToken and NoDedup")
)

// repeatWindow is how long a repeat of a callback is expected at most. The spec
// names no time.
const repeatWindow = 20 * time.Minute

// CallbackHandlerOptions configures [NewCallbackHandler].
type CallbackHandlerOptions struct {
	// Client is required: a client built by [New] with the store's
	// secret. The handler checks each callback with
	// [Client.VerifyCallback] and makes no requests with it.
	Client *Client

	// OnEvent is required. It receives a callback whose signature
	// verified, parsed with [ParseCallback]. An error makes the handler
	// answer 500; nil answers 200.
	//
	// The spec says the bank sends a callback when an order moves to
	// IN_PROCESS/WAITING_FOR_STORE_CONFIRM (the client accepted) and to
	// any FAIL state, and for a QR cart also SUCCESS/ACTIVE. Other
	// states come only from [Client.OrderState].
	//
	// Match OrderID against the orders this store created: the order_id
	// of [Client.CreateOrder], or the id of a QR cart. Take a callback as
	// a hint and read the order's state with [Client.OrderState] before
	// acting: the body carries no time, so it says what the state was
	// when the bank sent it. As the spec's flow has it, when OrderState
	// answers IN_PROCESS/WAITING_FOR_STORE_CONFIRM, hand over the goods,
	// then call [Client.ConfirmOrder]; a QR cart is confirmed without
	// that call, and its SUCCESS/ACTIVE is when to hand over
	// ([OrderStateInfo.IsPaid]; SUCCESS alone is also a returned order). Record the
	// handover once per order_id, so a callback that comes again does
	// not hand over the goods a second time. When ConfirmOrder fails,
	// keep the order and check it with OrderState again, as its godoc
	// says. Slow work, such as these requests, belongs in a queue.
	//
	// Repeats are recognised by order_id, state and order_sub_state, the
	// whole body ([DedupKey]), by default in this process's memory. For a
	// record that lasts, set Dedup, DedupContext or DedupClaim, or do it
	// in OnEvent. In OnEvent, keep the key in a persistent store, and
	// record it together with the work, in the same transaction, or
	// delete it when the work fails and return the error. A key that
	// stays recorded after a failure answers the next callback with the
	// same body 200 without handling it, which is why a deduper set here
	// records the key only after OnEvent succeeds and releases its claim
	// when OnEvent returns an error or panics. Within this handler,
	// callbacks of one order_id run OnEvent one at a time; one that
	// still waits 3 s after it arrived, or whose request ends meanwhile, is answered 503 (and
	// OnError is called). This does not extend across processes: with
	// several replicas, two of them can run OnEvent for the same order
	// at once; only DedupClaim keeps them from doing so for the same
	// callback.
	//
	// Its context does not end when the request does; see EventTimeout.
	OnEvent func(ctx context.Context, info *OrderStateInfo) error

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
	// recorded by the deduper, when the bank stops waiting or the connection
	// drops. [ClaimDeduper] says how long its lease has to be. The timeout
	// only ends the context: an OnEvent that ignores ctx runs on.
	//
	// The time before OnEvent is not part of it: up to 3 s after the
	// callback arrived for the wait for another callback of its order, then
	// 2 s for the deduper's check (Has or Claim). When one of them takes
	// longer, the answer is 503. The deduper's record gets 2 s after OnEvent.
	//
	// The handler answers after OnEvent returns. When the program stops,
	// call http.Server.Shutdown and then [CallbackHandler.WaitForHandlers],
	// with a context that lasts 10 s longer than EventTimeout, to let
	// callbacks finish.
	EventTimeout time.Duration

	// Dedup is optional. The handler skips a callback whose key
	// ([DedupKey]) a previous OnEvent processed successfully, answering
	// 200 without running OnEvent. Set at most one of Dedup,
	// DedupContext, DedupClaim and DedupToken.
	//
	// With none of them the handler uses its own [NewMemoryDeduper] with
	// the default capacity of 100 000 keys. That memory belongs to this
	// handler in this process: it is empty after a restart, and other
	// processes do not see it. NoDedup turns it off.
	//
	// It is not a protection against a replayed request: the signature
	// covers no time, so a callback someone captured verifies for as long
	// as the store's secret is the same, and the in-memory
	// [NewMemoryDeduper] forgets its keys on restart, and its oldest key
	// once it holds more than its capacity. Read the order's state with
	// [Client.OrderState] before acting, as OnEvent says. The spec does
	// not say whether the bank sends a callback again at all; a deduper
	// catches repeats that would otherwise run OnEvent twice.
	//
	// Callbacks of one order_id are serialized within this
	// CallbackHandler (see OnEvent): the second waits for the first to
	// finish, then checks Has, so OnEvent runs once for the same
	// callback. This does not extend across processes: with several
	// replicas, two of them can still receive the same callback at once
	// and both run OnEvent. Make OnEvent idempotent, or use DedupClaim,
	// if that matters.
	Dedup Deduper

	// DedupContext is the alternative to Dedup for stores whose calls
	// take a context and can fail (Redis, SQL). Setting both is an
	// error ([ErrDedupConflict]). It is serialized per order_id in the
	// same way as Dedup.
	//
	// When Has fails, the handler responds 503 without running OnEvent and
	// reports the error to OnError: a callback that is not handled is
	// better than a second handover. The status is 503 and not 500 because
	// the failure is temporary: nothing is wrong with the callback, only
	// the store cannot answer now. When Add fails after OnEvent succeeded,
	// the handler still responds 200 and reports the error. Has and Add each
	// run on a context that the request ending does not cancel, bounded by
	// 2 s: a Has that takes longer has failed.
	//
	// After a failed Add the handler remembers the key in memory (the
	// last 1024 such keys), so later callbacks with it to this handler,
	// including one already waiting for the first, are acknowledged
	// without running OnEvent. Other processes, and this one after a
	// restart, only see the store and may run OnEvent for it again.
	//
	// The spec does not say whether the bank sends a callback again
	// after a 503, so one refused while the store is down may not come
	// back: poll [Client.OrderState] for its order.
	DedupContext ContextDeduper

	// DedupClaim is the alternative to Dedup and DedupContext for
	// several replicas that share one store: checking and recording a
	// key is one atomic Claim, so two replicas that receive the same
	// callback at once do not both run OnEvent (see [ClaimDeduper]).
	// Setting more than one of the three is an error
	// ([ErrDedupConflict]). Within this handler callbacks are
	// serialized per order_id as with Dedup.
	//
	// ClaimDone → 200 without OnEvent. ClaimBusy → 503 without OnEvent. A
	// Claim error → 503 without OnEvent, as a failed Has of DedupContext,
	// also when Claim's 2 s run out;
	// an unknown state, a mistake in the ClaimDeduper that waiting does
	// not mend → 500 without OnEvent. After ClaimAcquired, an OnEvent
	// error releases the key and answers 500; a panic releases the key and
	// then propagates as a panic of the handler (net/http aborts the
	// connection, no answer is sent); a success completes it and answers
	// 200. A failed Complete is reported to OnError, still answered 200,
	// and remembered in memory as for DedupContext; until the lease runs
	// out other replicas see the key as busy. A failed Release is reported
	// to OnError; the key is then busy until its lease runs out.
	DedupClaim ClaimDeduper

	// DedupToken is DedupClaim for a store that can tell one claim of a key
	// from another: Complete and Release get the token that Claim returned, so
	// a claim that expired and now belongs to another replica stays as it is
	// (see [TokenDeduper]). The answers are those of DedupClaim. Set at most
	// one of the four.
	DedupToken TokenDeduper

	// NoDedup turns deduplication off, for an application whose OnEvent
	// recognises repeats itself: every callback that verifies runs OnEvent,
	// and none is remembered. Callbacks of one order_id still run one at a
	// time. Setting it together with a deduper is an error
	// ([ErrDedupConflict]).
	NoDedup bool

	// OnError is optional. It receives every rejected request (a missing
	// signature header, wrapping [ErrCallbackBadLength]; a bad signature,
	// [ErrCallbackBadLength] or [ErrCallbackSignatureMismatch]; a body
	// that is not a callback, [ErrIncompleteResponse]; an oversized one,
	// *http.MaxBytesError), a callback that stopped waiting for another
	// of its order (3 s after it arrived, or with its request's context error), errors from
	// OnEvent and from the deduper (a failed check, record or release,
	// and a key that is busy elsewhere). The handler adds neither the
	// dedup key nor values from the body to the errors it makes; errors
	// of OnEvent and of the deduper are passed on as they are. Use it
	// for logging and metrics.
	//
	// It also hears when a function of the application panics; the panic then
	// goes on to net/http, which gives no answer, so the delivery counts as
	// failed. A panic of OnError itself is swallowed and changes no answer.
	OnError func(err error)

	// MaxBodyBytes caps the request body; 0 or less means
	// [DefaultCallbackMaxBodyBytes]. A larger body is answered 413.
	MaxBodyBytes int64
}

// CallbackHandler is an http.Handler for the callbacks of Покупка
// частинами: mount it at the URL you give as result_callback
// ([CreateOrderRequest.ResultCallback], [CreateQRCartRequest.ResultCallback]).
//
// For a POST it checks that the signature header has the form of a
// signature, reads the body, checks the signature with
// [Client.VerifyCallback], parses the body with [ParseCallback] and
// passes it to [CallbackHandlerOptions.OnEvent]:
//
//   - no signature header, or one that is not base64 of 32 bytes → 401
//     before the body is read, which closes the connection;
//   - a bad signature → 401;
//   - body over the limit → 413, at once when Content-Length says so;
//   - body that did not arrive whole within
//     [CallbackHandlerOptions.BodyTimeout] → 408;
//   - a signed body that is not a callback (no order_id or state, or a
//     key repeated in its object at any depth) → 400;
//   - a callback that still waits for another of its order 3 s after it
//     arrived, or whose request
//     ended meanwhile → 503 without OnEvent;
//   - a callback already processed → 200 without OnEvent. The handler
//     deduplicates by default, in the memory of this process
//     ([CallbackHandlerOptions.Dedup]; [CallbackHandlerOptions.NoDedup]
//     turns it off);
//   - a callback held by another replica ([ClaimBusy]), or a deduper
//     that cannot be asked → 503 without OnEvent;
//   - OnEvent returned an error → 500; otherwise 200.
//
// Other methods get 405 with Allow: the spec describes only the POST.
//
// The spec does not say how long the bank waits for the answer, nor
// whether it sends a callback again after an answer other than 200. The
// handler answers 500 on an error so that a callback that is sent again
// runs OnEvent again, but do not count on it: as the spec advises, poll
// [Client.OrderState] for an order whose callback did not arrive or
// failed.
//
// The signature is HMAC-SHA256 with the store's own secret, so a
// callback that verifies was signed for this store; the URL needs no
// secret segment. Build handlers with [NewCallbackHandler]; the zero
// value answers POST with 503.
type CallbackHandler struct {
	opts    CallbackHandlerOptions
	maxBody int64
	timeout time.Duration
	dedup   TokenDeduper // from the options or the default; nil with NoDedup
	// unrecorded holds keys whose OnEvent succeeded but whose
	// DedupContext.Add, DedupClaim.Complete or DedupToken.Complete failed, so
	// this process does not run OnEvent for them again. Nil with Dedup, the
	// default deduper and NoDedup, which cannot fail.
	unrecorded *MemoryDeduper
	// inflight serializes the callbacks of one order_id, so a repeated
	// callback does not run OnEvent alongside the first, and the
	// deduper's check, OnEvent and its record run as a unit.
	inflight keylock.Map
	// running counts the verified deliveries, for WaitForHandlers.
	running inprogress.Counter
	// memory is the set of the deduper when that is a MemoryDeduper.
	memory *memdedup.Set
}

// NewCallbackHandler validates opts and returns a handler. It does no
// I/O.
//
//	cli, err := installment.New(storeID, secret)
//	if err != nil {
//		return err
//	}
//	h, err := installment.NewCallbackHandler(installment.CallbackHandlerOptions{
//		Client: cli,
//		OnEvent: func(ctx context.Context, info *installment.OrderStateInfo) error {
//			return queue.Put(ctx, info)
//		},
//	})
//	if err != nil {
//		return err
//	}
//	http.Handle("POST /installment/callback", h)
//
// A client not built by [New], which has no secret, is refused with an
// error wrapping [ErrEmptySecret]; more than one deduper, or one
// together with NoDedup, with [ErrDedupConflict].
func NewCallbackHandler(opts CallbackHandlerOptions) (*CallbackHandler, error) {
	if opts.Client == nil {
		return nil, ErrNilClient
	}
	if !opts.Client.hasSecret() {
		return nil, fmt.Errorf("%w: CallbackHandlerOptions.Client was not built by New", ErrEmptySecret)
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
		maxBody = DefaultCallbackMaxBodyBytes
	}
	timeout := opts.EventTimeout
	if timeout <= 0 {
		timeout = defaultCallbackEventTimeout
	}

	h := &CallbackHandler{opts: opts, maxBody: maxBody, timeout: timeout}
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

// WaitForHandlers waits until the callbacks this handler is processing are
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
func (h *CallbackHandler) WaitForHandlers(ctx context.Context) error {
	return h.running.Wait(ctx, "installment")
}

// ServeHTTP implements http.Handler.
func (h *CallbackHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reader := bodyread.Begin(w, r, h.opts.BodyTimeout)
	apphook.Serve(h.opts.OnError, "installment", func() { h.serve(w, r, reader) })
}

func (h *CallbackHandler) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}
	// The wait for another callback ends 3 s after this.
	arrived := time.Now()
	if h.opts.Client == nil || h.opts.OnEvent == nil {
		h.reportError(errors.New("installment: CallbackHandler not initialized, use NewCallbackHandler"))
		http.Error(w, "not ready", http.StatusServiceUnavailable)

		return
	}

	// What no secret could have made is refused before the body is read.
	sign := r.Header.Get(HeaderSignature)
	if sign == "" {
		h.reportError(fmt.Errorf("installment: rejected callback: %w: the %s header is missing",
			ErrCallbackBadLength, HeaderSignature))
		http.Error(w, "missing signature", http.StatusUnauthorized)

		return
	}
	if serr := checkSignatureForm(sign); serr != nil {
		h.reportError(fmt.Errorf("installment: rejected callback: %w", serr))
		http.Error(w, "bad signature", http.StatusUnauthorized)

		return
	}

	body, err := reader.Read(h.maxBody)
	if err != nil {
		h.reportError(fmt.Errorf("installment: rejected callback: %w", err))
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "read body", http.StatusRequestTimeout)
		}

		return
	}

	if verr := h.opts.Client.VerifyCallback(body, sign); verr != nil {
		h.reportError(fmt.Errorf("installment: rejected callback: %w", verr))
		http.Error(w, "bad signature", http.StatusUnauthorized)

		return
	}

	defer h.running.Begin()()
	info, err := ParseCallback(body)
	if err != nil {
		h.delivered(r, body).Unparsed().Serve(w, func(w http.ResponseWriter) {
			h.reportError(fmt.Errorf("installment: rejected callback: %w", err))
			http.Error(w, "malformed callback", http.StatusBadRequest)
		})

		return
	}

	h.delivered(r, body).Values(*info).Serve(w, func(w http.ResponseWriter) { h.deliver(w, r, arrived, info) })
}

// deliver runs OnEvent for a verified callback, one at a time per
// order_id, consulting the deduper around it. A callback waits
// until 3 s after it arrived, or until its own request's context ends, and is then answered
// 503. A callback that waited for the first with the same key then
// sees the key recorded and acks without running OnEvent; if the
// first one's OnEvent failed, it runs OnEvent; if only recording the
// key failed, it still acks (see unrecorded). Across processes, only a
// [ClaimDeduper] keeps two callbacks from both running it.
//
// From the deduper's check on nothing ends with the request: once a callback
// holds the key, a dropped connection cannot leave it claimed but neither
// completed nor released.
func (h *CallbackHandler) deliver(w http.ResponseWriter, r *http.Request, arrived time.Time, info *OrderStateInfo) {
	unlock, err := h.inflight.LockWithin(r.Context(), info.OrderID, keylock.Left(arrived))
	if err != nil {
		h.reportError(fmt.Errorf("installment: wait for another callback of the same order: %w", err))
		http.Error(w, "concurrent callback in progress", http.StatusServiceUnavailable)

		return
	}
	// Deferred so a panicking OnEvent still releases the order.
	defer unlock()

	if h.dedup == nil {
		ctx, cancel := h.eventContext(r)
		defer cancel()
		if err = h.opts.OnEvent(ctx, info); err != nil {
			h.reportError(fmt.Errorf("installment: OnEvent: %w", err))
			http.Error(w, "callback failed", http.StatusInternalServerError)

			return
		}
		w.WriteHeader(http.StatusOK)

		return
	}

	// Built from the parsed body of a callback whose signature verified:
	// ParseCallback refuses a blank order_id, so the key is never "".
	key := DedupKey(info)
	if h.unrecorded != nil && h.unrecorded.Has(key) {
		// OnEvent already succeeded here; only the store missed it.
		w.WriteHeader(http.StatusOK)

		return
	}
	token, acquired := h.claim(r.Context(), w, key)
	if !acquired {
		return
	}

	completed := false
	// Deferred so a panicking OnEvent releases the claim too; registered
	// after unlock, so it runs first and a waiter here sees it released.
	defer func() {
		if !completed {
			h.releaseClaim(r.Context(), key, token)
		}
	}()
	// Made here, so OnEvent has all of EventTimeout.
	ctx, cancel := h.eventContext(r)
	defer cancel()
	if err = h.opts.OnEvent(ctx, info); err != nil {
		h.reportError(fmt.Errorf("installment: OnEvent: %w", err))
		// The key is released, not recorded, so a callback sent again
		// runs OnEvent again.
		http.Error(w, "callback failed", http.StatusInternalServerError)

		return
	}
	completed = true
	// OnEvent has run; failing the response now would only invite the
	// callback again. Complete gets its own bound, not what is left of
	// EventTimeout, so an OnEvent that used it up is recorded.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), dedupAddTimeout)
	err = h.dedup.Complete(rctx, key, token)
	rcancel()
	if err != nil {
		// The key is kept before the report, in case OnError panics.
		if h.unrecorded != nil {
			h.unrecorded.Add(key)
		}
		h.reportError(fmt.Errorf("installment: dedup record: %w", err))
	}
	h.reportForgotten()
	w.WriteHeader(http.StatusOK)
}

// eventContext returns the context for OnEvent. It does not end with the
// request: the bank hanging up must not stop OnEvent halfway through a write.
func (h *CallbackHandler) eventContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), h.timeout)
}

// claim claims key in the deduper. acquired is true when the caller now
// holds the key and runs OnEvent; otherwise it has answered the
// request. Its errors do not include the key.
func (h *CallbackHandler) claim(ctx context.Context, w http.ResponseWriter, key string) (token string, acquired bool) {
	st, token, err := dedupclaim.Claim(ctx, h.dedup, key)
	if err != nil {
		// Fail closed, as the SDK's other handlers do: a callback that
		// is not handled is better than a second handover. 503, because a
		// store that cannot answer now is a temporary failure.
		h.reportError(fmt.Errorf("installment: dedup check: %w", err))
		http.Error(w, "dedup check failed", http.StatusServiceUnavailable)

		return "", false
	}
	switch st {
	case ClaimAcquired:
		return token, true
	case ClaimDone:
		w.WriteHeader(http.StatusOK)
	case ClaimBusy:
		h.reportError(errors.New("installment: callback is being processed elsewhere"))
		http.Error(w, "callback in progress", http.StatusServiceUnavailable)
	default:
		h.reportError(fmt.Errorf("installment: dedup check: unknown claim state %d", st))
		http.Error(w, "dedup check failed", http.StatusInternalServerError)
	}

	return "", false
}

// releaseClaim drops a claim whose OnEvent did not succeed, with its
// own bound like Complete, so a timed-out OnEvent is still released.
func (h *CallbackHandler) releaseClaim(ctx context.Context, key, token string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dedupAddTimeout)
	defer cancel()
	if err := h.dedup.Release(ctx, key, token); err != nil {
		h.reportError(fmt.Errorf("installment: dedup release: %w", err))
	}
}

func (h *CallbackHandler) reportError(err error) {
	apphook.Report(h.opts.OnError, err)
}

// reportForgotten tells OnError when the MemoryDeduper forgot a key that a
// repeat may still need.
func (h *CallbackHandler) reportForgotten() {
	if h.memory != nil && h.memory.ForgotTooEarly() {
		h.reportError(errors.New("installment: the in-memory deduper is full and forgot a key used less than 20 minutes ago, " +
			"so a repeat of that callback would run again: raise the capacity of NewMemoryDeduper or use a store"))
	}
}
