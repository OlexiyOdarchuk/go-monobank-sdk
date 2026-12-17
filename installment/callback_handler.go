package installment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
)

// DefaultCallbackMaxBodyBytes caps the callback body when
// [CallbackHandlerOptions.MaxBodyBytes] is not set. A callback is three
// short fields; 1 MiB is the cap of the SDK's other handlers.
const DefaultCallbackMaxBodyBytes = 1 << 20

// defaultCallbackEventTimeout is [CallbackHandlerOptions.EventTimeout]
// when it is not set, the same as in the SDK's other handlers.
const defaultCallbackEventTimeout = 30 * time.Second

// CallbackHandler configuration errors.
var (
	// ErrNilClient indicates that CallbackHandlerOptions.Client is not
	// set.
	ErrNilClient = errors.New("installment: CallbackHandlerOptions.Client is required")
	// ErrNilOnEvent indicates that CallbackHandlerOptions.OnEvent is not
	// set.
	ErrNilOnEvent = errors.New("installment: CallbackHandlerOptions.OnEvent is required")
)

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
	// that call, and its SUCCESS/ACTIVE is when to hand over. Record the
	// handover once per order_id, so a callback that comes again does
	// not hand over the goods a second time. When ConfirmOrder fails,
	// keep the order and check it with OrderState again, as its godoc
	// says. Slow work, such as these requests, belongs in a queue.
	//
	// Deduplicate by order_id, state and order_sub_state: the whole
	// body. Keep the key in a persistent store, and record it together
	// with the work, in the same transaction, or delete it when the work
	// fails and return the error. A key that stays recorded after a
	// failure answers the next callback with the same body 200 without
	// handling it. Within this handler, callbacks of one order_id run
	// OnEvent one at a time; one that waits and whose request ends
	// meanwhile is answered 503 (and OnError is called). This does not
	// extend across processes: with several replicas, two of them can
	// run OnEvent for the same order at once.
	//
	// Its context does not end when the request does; see EventTimeout.
	OnEvent func(ctx context.Context, info *OrderStateInfo) error

	// EventTimeout bounds OnEvent. 0 or a negative value means 30 s.
	//
	// OnEvent's context keeps the request's values but does not end when
	// the request does, so a database write in OnEvent still finishes
	// when the bank stops waiting or the connection drops. The timeout
	// only ends the context: an OnEvent that ignores ctx runs on.
	//
	// The handler answers after OnEvent returns. http.Server.Shutdown
	// waits for it, so give Shutdown's context more than EventTimeout to
	// let callbacks finish.
	EventTimeout time.Duration

	// OnError is optional. It receives every rejected request (a missing
	// signature header, wrapping [ErrCallbackBadLength]; a bad signature,
	// [ErrCallbackBadLength] or [ErrCallbackSignatureMismatch]; a body
	// that is not a callback, [ErrIncompleteResponse]; an oversized one,
	// *http.MaxBytesError), a callback that stopped waiting for another
	// of its order (with its request's context error) and errors from
	// OnEvent. The errors never include the body. Use it for logging and
	// metrics.
	OnError func(err error)

	// MaxBodyBytes caps the request body; 0 or less means
	// [DefaultCallbackMaxBodyBytes]. A larger body is answered 413.
	MaxBodyBytes int64
}

// CallbackHandler is an http.Handler for the callbacks of Покупка
// частинами: mount it at the URL you give as result_callback
// ([CreateOrderRequest.ResultCallback], [CreateQRCartRequest.ResultCallback]).
//
// For a POST it reads the body, checks the signature header with
// [Client.VerifyCallback], parses the body with [ParseCallback] and
// passes it to [CallbackHandlerOptions.OnEvent]:
//
//   - no signature header, or a bad signature → 401;
//   - body over the limit → 413;
//   - a signed body that is not a callback (no order_id or state) → 400;
//   - a callback whose request ends while it waits for another of its
//     order → 503 without OnEvent;
//   - OnEvent returned an error → 500; otherwise 200.
//
// Other methods get 405: the spec describes only the POST.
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
	// inflight serializes the callbacks of one order_id, so a repeated
	// callback does not run OnEvent alongside the first.
	inflight keylock.Map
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
// error wrapping [ErrEmptySecret].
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
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultCallbackMaxBodyBytes
	}
	timeout := opts.EventTimeout
	if timeout <= 0 {
		timeout = defaultCallbackEventTimeout
	}

	return &CallbackHandler{opts: opts, maxBody: maxBody, timeout: timeout}, nil
}

// ServeHTTP implements http.Handler.
func (h *CallbackHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}
	if h.opts.Client == nil || h.opts.OnEvent == nil {
		h.reportError(errors.New("installment: CallbackHandler not initialized, use NewCallbackHandler"))
		http.Error(w, "not ready", http.StatusServiceUnavailable)

		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBody))
	if err != nil {
		h.reportError(fmt.Errorf("installment: rejected callback: read body: %w", err))
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "read body", http.StatusBadRequest)
		}

		return
	}

	sign := r.Header.Get(HeaderSignature)
	if sign == "" {
		h.reportError(fmt.Errorf("installment: rejected callback: %w: the %s header is missing",
			ErrCallbackBadLength, HeaderSignature))
		http.Error(w, "missing signature", http.StatusUnauthorized)

		return
	}
	if verr := h.opts.Client.VerifyCallback(body, sign); verr != nil {
		h.reportError(fmt.Errorf("installment: rejected callback: %w", verr))
		http.Error(w, "bad signature", http.StatusUnauthorized)

		return
	}

	info, err := ParseCallback(body)
	if err != nil {
		h.reportError(fmt.Errorf("installment: rejected callback: %w", withoutBody(err)))
		http.Error(w, "malformed callback", http.StatusBadRequest)

		return
	}

	h.deliver(w, r, info)
}

// deliver runs OnEvent for a verified callback, one at a time per
// order_id. A callback that waits does so on its own request's context
// and is answered 503 when that ends.
func (h *CallbackHandler) deliver(w http.ResponseWriter, r *http.Request, info *OrderStateInfo) {
	unlock, err := h.inflight.Lock(r.Context(), info.OrderID)
	if err != nil {
		h.reportError(fmt.Errorf("installment: wait for another callback of the same order: %w", err))
		http.Error(w, "concurrent callback in progress", http.StatusServiceUnavailable)

		return
	}
	// Deferred so a panicking OnEvent still releases the order.
	defer unlock()

	// Not cancelled with the request: the bank hanging up must not stop
	// OnEvent halfway through a write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), h.timeout)
	defer cancel()
	if err := h.opts.OnEvent(ctx, info); err != nil {
		h.reportError(fmt.Errorf("installment: OnEvent: %w", err))
		http.Error(w, "callback failed", http.StatusInternalServerError)

		return
	}
	w.WriteHeader(http.StatusOK)
}

// withoutBody returns ParseCallback's error with the decoder's message
// replaced: a syntax error quotes a character of the body, and a type
// error quotes a number from it. The result still wraps
// ErrIncompleteResponse.
func withoutBody(err error) error {
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Errorf("%w: parse callback: not JSON (offset %d)", ErrIncompleteResponse, se.Offset)
	}
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return fmt.Errorf("%w: parse callback: field %q is not a %s", ErrIncompleteResponse, te.Field, te.Type)
	}

	return err
}

func (h *CallbackHandler) reportError(err error) {
	if h.opts.OnError != nil {
		h.opts.OnError(err)
	}
}
