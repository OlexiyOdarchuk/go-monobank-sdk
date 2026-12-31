package corporate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/apphook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress"
)

// DefaultSignatureCallbackMaxBodyBytes is the cap on the body of a monoKEP
// callback used when [SignatureCallbackOptions.MaxBodyBytes] is not set.
const DefaultSignatureCallbackMaxBodyBytes = 1 << 20

// defaultSignatureCallbackEventTimeout is
// [SignatureCallbackOptions.EventTimeout] when it is not set.
const defaultSignatureCallbackEventTimeout = 30 * time.Second

// maxCallbackRequestIDLen is the longest requestId passed on, in bytes. The
// spec sets no length; its example has 23 characters.
const maxCallbackRequestIDLen = 1 << 10

// ErrNilOnRequestID indicates that SignatureCallbackOptions.OnRequestID is
// not set.
var ErrNilOnRequestID = errors.New("corporate: SignatureCallbackOptions.OnRequestID is required")

// SignatureCallbackOptions configures [NewSignatureCallbackHandler].
type SignatureCallbackOptions struct {
	// OnRequestID is required. It receives the requestId of the callback
	// and nothing else from it. An error makes the handler answer 500; nil
	// answers 200.
	//
	// The id is unverified. Ignore one that you did not get from
	// [Client.SignatureCreate]; for your own request read the state with
	// [Client.SignatureStatus] before acting on it, and limit how often you
	// do so for one id.
	//
	// The handler does not merge repeats: OnRequestID runs for every
	// callback, and callbacks with the same id can run at the same time.
	//
	// Its context does not end when the request does; see EventTimeout.
	OnRequestID func(ctx context.Context, requestID string) error

	// EventTimeout bounds OnRequestID. 0 or a negative value means 30 s.
	//
	// OnRequestID's context keeps the request's values but does not end
	// when the request does, so a write in progress still finishes when the
	// sender stops waiting. The timeout only ends the context: an
	// OnRequestID that ignores ctx runs on. The handler answers after
	// OnRequestID returns. When the program stops, call http.Server.Shutdown
	// and then [SignatureCallbackHandler.WaitForHandlers], with a context that
	// lasts 15 s longer than EventTimeout.
	EventTimeout time.Duration

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// it gets the request; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// MaxBodyBytes caps the request body; 0 or less means
	// [DefaultSignatureCallbackMaxBodyBytes]. A larger body is answered
	// 413. The body holds up to 10 documents with their signers'
	// signatures, so leave room for them.
	MaxBodyBytes int64

	// OnError is optional. It receives the error of every refused POST
	// (*http.MaxBytesError for a body over the limit) and the errors of
	// OnRequestID, wrapped. The handler adds neither the requestId nor the
	// body to them.
	//
	// It also hears when a function of the application panics; the panic then
	// goes on to net/http, which gives no answer, so the delivery counts as
	// failed. A panic of OnError itself is swallowed and changes no answer.
	OnError func(err error)
}

// SignatureCallbackHandler is an http.Handler for the requests the bank
// sends to a monoKEP callbackUrl ([SignatureCreateRequest.CallbackURL]).
// It passes only the requestId to
// [SignatureCallbackOptions.OnRequestID]; read the state itself with
// [Client.SignatureStatus].
//
// The spec (v261113) does not mention a signature; monobank staff said in
// the developer chat on 2026-12-14 that the callback carries no X-Key-Id
// or X-Sign. The handler therefore checks no signature, does not look at
// these headers, and does not pass on the documents and their status.
//
// Mount it on a path of its own, not on the one of [BankRequestHandler],
// and put a random segment in it, as the spec's example of callbackUrl
// does (https://example.com/some_random_data_for_security).
//
// A callback may never arrive. Poll [Client.SignatureStatus] as well, until
// the request is finished or its 72 h ([SignatureRequestTTL]) are over.
//
// For a POST it reads the body and answers:
//
//   - body over the limit → 413, at once when Content-Length says so;
//   - body that did not arrive whole within
//     [SignatureCallbackOptions.BodyTimeout] → 408;
//   - not one JSON object with a single string requestId, or an id that is
//     blank, has a control character or is longer than 1 KiB → 400;
//   - OnRequestID returned an error → 500; otherwise 200.
//
// Other methods get 405 with Allow.
type SignatureCallbackHandler struct {
	opts    SignatureCallbackOptions
	maxBody int64
	// running counts the callbacks OnRequestID runs for, for WaitForHandlers.
	running inprogress.Counter
}

// NewSignatureCallbackHandler validates opts and returns a handler. A nil
// [SignatureCallbackOptions.OnRequestID] is [ErrNilOnRequestID].
//
//	h, err := corporate.NewSignatureCallbackHandler(corporate.SignatureCallbackOptions{
//		OnRequestID: func(ctx context.Context, requestID string) error {
//			if !requests.Has(ctx, requestID) {
//				return nil
//			}
//			return queue.Put(ctx, requestID) // a worker calls SignatureStatus
//		},
//	})
//	if err != nil {
//		return err
//	}
//	http.Handle("/mono/kep/"+randomSegment, h)
func NewSignatureCallbackHandler(opts SignatureCallbackOptions) (*SignatureCallbackHandler, error) {
	if opts.OnRequestID == nil {
		return nil, ErrNilOnRequestID
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultSignatureCallbackMaxBodyBytes
	}

	return &SignatureCallbackHandler{opts: opts, maxBody: maxBody}, nil
}

// WaitForHandlers waits until OnRequestID has returned, or panicked, for every
// callback it runs for, or until ctx ends. Call it when the program stops, after
// http.Server.Shutdown: over HTTP/2 Shutdown does not wait for a handler
// whose connection the sender has closed, and the program would end while
// OnRequestID runs. Give both a context that lasts 15 s
// longer than EventTimeout.
//
// A callback has no signature, so it counts from the call of OnRequestID on;
// a request the handler refuses never counts. WaitForHandlers stops nothing: a
// callback that arrives meanwhile is processed and waited for as well.
//
// If ctx ends first, the error wraps ctx.Err() and says how many callbacks
// are still being processed.
func (h *SignatureCallbackHandler) WaitForHandlers(ctx context.Context) error {
	return h.running.Wait(ctx, "corporate")
}

// ServeHTTP implements http.Handler.
func (h *SignatureCallbackHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reader := bodyread.Begin(w, r, h.opts.BodyTimeout)
	apphook.Serve(h.opts.OnError, "corporate", func() { h.serve(w, r, reader) })
}

func (h *SignatureCallbackHandler) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}
	if h.opts.OnRequestID == nil {
		h.reportError(errors.New("corporate: SignatureCallbackHandler not initialized, use NewSignatureCallbackHandler"))
		http.Error(w, "not ready", http.StatusServiceUnavailable)

		return
	}

	body, err := reader.Read(h.maxBody)
	if err != nil {
		h.reportError(fmt.Errorf("corporate: rejected signature callback: %w", err))
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "read body", http.StatusRequestTimeout)
		}

		return
	}
	id, err := callbackRequestID(body)
	if err != nil {
		h.reportError(fmt.Errorf("corporate: rejected signature callback: %w", err))
		http.Error(w, "malformed callback", http.StatusBadRequest)

		return
	}

	timeout := h.opts.EventTimeout
	if timeout <= 0 {
		timeout = defaultSignatureCallbackEventTimeout
	}
	defer h.running.Begin()()
	// Not cancelled with the request: the sender hanging up must not stop
	// OnRequestID halfway through a write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
	defer cancel()
	if err := h.opts.OnRequestID(ctx, id); err != nil {
		h.reportError(fmt.Errorf("corporate: OnRequestID: %w", err))
		http.Error(w, "callback failed", http.StatusInternalServerError)

		return
	}
	w.WriteHeader(http.StatusOK)
}

// callbackRequestID reads the requestId of a callback body. Only the exact
// key is read, a repeated one is refused, and the documents may have any
// shape. The errors never include the body.
func callbackRequestID(body []byte) (string, error) {
	root, ok := eventjson.Read(body)
	id, _ := eventjson.Once(root, "requestId").(string)
	switch {
	case !ok || strings.TrimSpace(id) == "":
		return "", errors.New("no single requestId in a JSON object")
	case len(id) > maxCallbackRequestIDLen:
		return "", fmt.Errorf("requestId is longer than %d bytes", maxCallbackRequestIDLen)
	case strings.ContainsFunc(id, unicode.IsControl):
		return "", errors.New("requestId has a control character")
	}

	return id, nil
}

func (h *SignatureCallbackHandler) reportError(err error) {
	apphook.Report(h.opts.OnError, err)
}
