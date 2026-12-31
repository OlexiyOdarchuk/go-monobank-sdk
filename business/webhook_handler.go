package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/apphook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/dedupclaim"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/memdedup"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// DefaultWebhookMaxBodyBytes caps the body of a payment webhook when
// [WebhookHandlerOptions.MaxBodyBytes] is not set. An event is about a
// kilobyte; 1 MiB is the cap of the SDK's other handlers.
const DefaultWebhookMaxBodyBytes = 1 << 20

// defaultWebhookEventTimeout is [WebhookHandlerOptions.EventTimeout] when it
// is not set, the same as in the SDK's other handlers.
const defaultWebhookEventTimeout = 30 * time.Second

// webhookTokensTimeout bounds [WebhookHandlerOptions.Tokens], so that a
// token store that hangs leaves most of the bank's 15 s to the event.
const webhookTokensTimeout = 3 * time.Second

// dedupRecordTimeout bounds [ContextDeduper.Add], [ClaimDeduper.Complete]
// and [ClaimDeduper.Release]. They run detached from the request, so the
// bank hanging up does not cancel the record; the bound keeps a stuck store
// from holding the request indefinitely.
const dedupRecordTimeout = dedupclaim.Timeout

// unrecordedCapacity bounds the in-memory set of keys whose event was
// processed but could not be recorded. This process never tries to record
// such a key again while it is in the set: a repeat is answered from memory,
// without asking the store.
const unrecordedCapacity = 1024

// ErrInvalidWebhookHandler indicates options [NewWebhookHandler] refuses.
// The error text names the field and the rule that failed (for example
// "SigningSecrets: the list is empty") and never includes a value.
var ErrInvalidWebhookHandler = errors.New("business: invalid webhook handler options")

// repeatWindow is how long a repeat of an event can come: up to 4 repeats, 4
// minutes apart, per bank support (2026-12-24).
const repeatWindow = 20 * time.Minute

// WebhookHandlerOptions configures [NewWebhookHandler].
//
// [WebhookHandlerOptions.LogValue] and [WebhookHandlerOptions.Format] hide
// the signing secrets. Do not keep the options after the handler is built:
// their fields hold the secrets as they are.
type WebhookHandlerOptions struct {
	// SigningSecrets is required: the [WebhookRequest.SigningSecret] given
	// to [Client.SaveWebhook], exactly the same text. Normally it is one
	// secret. While you replace it, list both the new and the old one: the
	// bank and this program do not switch at the same moment, and a delivery
	// refused for its signature is not repeated. For how long to
	// keep the old one, see "Replacing the secret" of [TokenHandler]. Each
	// secret has to be non-empty and valid UTF-8. NewWebhookHandler copies
	// the list.
	SigningSecrets []string

	// Tokens is required. It returns every access_token your token endpoint
	// ([WebhookRequest.TokenURL]) issued that has not expired yet: accept
	// each one for its whole expires_in, also after a newer one was issued.
	// With [TokenHandler] serving that endpoint, set its method
	// [TokenHandler.Tokens] here. The function is called for every delivery
	// that carries a bearer token and well-formed X-Bank-* headers; keep your own one fast.
	//
	// Its context is the request's, limited to 3 s. An error, or a list
	// without a non-empty token, is answered 503 and the bank delivers the
	// event again: a token store that is down or was just restarted must not
	// turn payments away for good, as the 401 for an unknown token does. The
	// error goes to OnError as it is, so do not put a token in it.
	Tokens func(ctx context.Context) ([]string, error)

	// OnEvent is required. It receives a verified payment event. A nil error
	// is answered 200. An error is answered 500, and the bank delivers the
	// event again: per bank support (2026-12-24) after 4 minutes, up to five
	// attempts in all; the spec guarantees neither.
	//
	// Store the event or put it in a queue, and return: the bank waits 15 s
	// for the whole response. Return nil only once the event is safe,
	// because the bank does not repeat it after a 200. An event that fails
	// the same way every time, such as one whose
	// [WebhookPayment.AmountMoney] returns an error, is better stored for a
	// person to look at than refused.
	//
	// Events may arrive out of order; see [WebhookEvent] for when to count
	// money as received. Within this handler the events of one payment
	// (Payment.ID) run one at a time.
	//
	// Its context does not end when the request does; see EventTimeout.
	OnEvent func(ctx context.Context, event *WebhookEvent) error

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// it gets the request; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// OnUnparsed is required. It receives an event the bank signed and this
	// SDK could not read, see [UnparsedWebhook]. Answers are as for OnEvent:
	// after a nil error the bank does not deliver the event again, so store
	// Body, which may be kept, and alert someone.
	OnUnparsed func(ctx context.Context, u *UnparsedWebhook) error

	// OnError is optional. It receives the reason of every answer that is
	// not 200, except the 405 for another method, and what does not change
	// the answer: a Content-Type other than application/json, and a deduper
	// that failed to record or release a key. Refusals match
	// [ErrWebhookToken], [ErrWebhookHeader], [ErrWebhookVersion],
	// [ErrWebhookBadSignature], [ErrWebhookStale] and *http.MaxBytesError.
	//
	// The texts the handler makes contain no token, secret, signature, dedup
	// key or value from the body. Errors of Tokens, OnEvent, OnUnparsed and
	// the deduper are passed on, wrapped, with their own text. Use it for
	// logging and metrics.
	//
	// It also hears when a function of the application panics; the panic then
	// goes on to net/http, which gives no answer, so the delivery counts as
	// failed. A panic of OnError itself is swallowed and changes no answer.
	OnError func(err error)

	// EventTimeout bounds OnEvent or OnUnparsed. 0 or a negative value means
	// 30 s.
	//
	// The function's context keeps the request's values
	// but does not end when the request does: when the bank hangs up after
	// 15 s, a slow database write still finishes and is recorded by the
	// deduper, so the delivery that follows is answered 200 without running
	// the function again. The timeout only ends the context: a function that
	// ignores it runs on and holds the request.
	//
	// The time before the function is not part of it: up to 3 s after the
	// delivery arrived for the wait for Tokens and for another delivery of
	// the payment, then 2 s for the deduper's check (Has or Claim). When one
	// of them takes longer, the answer is 503. The deduper's record gets 2 s
	// after the function.
	EventTimeout time.Duration

	// MaxBodyBytes caps the request body; 0 or less means
	// [DefaultWebhookMaxBodyBytes]. A larger body is answered 413.
	MaxBodyBytes int64

	// Dedup recognises an event that was already processed, which is then
	// answered 200 without running OnEvent or OnUnparsed: the bank delivers
	// at least once. Set at most one of Dedup, DedupContext,
	// DedupClaim and DedupToken.
	// With none, the handler uses [NewMemoryDeduper] with its default
	// capacity of 100 000 keys. Its memory is empty after a restart and is not
	// shared between instances, so for production set a store that lasts
	// (see [Deduper]), and make OnEvent safe to run twice.
	//
	// Deliveries of one payment are serialized within this handler: a repeat
	// waits for the first to finish and then finds it recorded. One that still
	// waits 3 s after it arrived, or whose request ends meanwhile, is answered
	// 503. With several instances, two of them can still process the same
	// event at once; DedupClaim prevents that.
	Dedup Deduper

	// DedupContext is the alternative to Dedup for stores whose calls take a
	// context and can fail (Redis, SQL).
	//
	// When Has fails, the answer is 503 without running the function: a
	// later delivery is better than handling a payment twice, and a store
	// that cannot answer now is a temporary failure, so the bank delivers
	// the event again. When Add fails after the function succeeded, the
	// answer is still 200, the error goes to OnError, and this handler
	// remembers the key in memory (the last 1024 such keys). Other
	// instances, and this one after a restart, only see the store. Has and
	// Add each run on a context that the request ending does not cancel,
	// bounded by 2 s: a Has that takes longer has failed.
	DedupContext ContextDeduper

	// DedupClaim is the alternative to Dedup and DedupContext for several
	// instances that share one store: checking and recording a key is one
	// atomic Claim (see [ClaimDeduper]).
	//
	// ClaimDone is answered 200 and ClaimBusy 503, both without running the
	// function; a Claim that fails, 503, as for Has; one that returns an
	// unknown state, a mistake in the deduper that waiting does not mend,
	// 500. After ClaimAcquired, an error of the function releases the key
	// and is answered 500; a panic releases it and goes on as a panic of the
	// handler; a success completes it. A Complete that fails is treated as a
	// failed Add of DedupContext; until the lease ends other instances see
	// the key as busy. A Release that fails is reported to OnError; the key
	// is busy until its lease ends.
	DedupClaim ClaimDeduper

	// DedupToken is DedupClaim for a store that can tell one claim of a key
	// from another: Complete and Release get the token that Claim returned, so
	// a claim that expired and now belongs to another replica stays as it is
	// (see [TokenDeduper]). The answers are those of DedupClaim. Set at most
	// one of the four.
	DedupToken TokenDeduper
}

// LogValue implements [slog.LogValuer]: the limits and which options are
// set. The signing secrets are shown as "***".
func (o WebhookHandlerOptions) LogValue() slog.Value {
	secrets := ""
	if len(o.SigningSecrets) > 0 {
		secrets = redact.Mask
	}

	return slog.GroupValue(
		slog.String("signingSecrets", secrets),
		slog.Bool("tokensSet", o.Tokens != nil),
		slog.Bool("onEventSet", o.OnEvent != nil),
		slog.Bool("onUnparsedSet", o.OnUnparsed != nil),
		slog.Bool("onErrorSet", o.OnError != nil),
		slog.Duration("bodyTimeout", o.BodyTimeout),
		slog.Duration("eventTimeout", o.EventTimeout),
		slog.Int64("maxBodyBytes", o.MaxBodyBytes),
		slog.Bool("dedupSet", o.Dedup != nil),
		slog.Bool("dedupContextSet", o.DedupContext != nil),
		slog.Bool("dedupClaimSet", o.DedupClaim != nil),
		slog.Bool("dedupTokenSet", o.DedupToken != nil),
	)
}

// Format prints, for every verb, the masked view that
// [WebhookHandlerOptions.LogValue] gives slog.
func (o WebhookHandlerOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// WebhookHandler is an http.Handler for the payment events of corp-api:
// mount it at the address given to [Client.SaveWebhook] as
// [WebhookRequest.HookURL]. Build it with [NewWebhookHandler]; the zero
// value answers POST with 503.
//
// # Setting up
//
// The bank calls your token endpoint ([WebhookRequest.TokenURL]) while
// SaveWebhook runs, and may deliver events right after it. So first serve
// both addresses, then call SaveWebhook. [TokenHandler] is a ready token
// endpoint; an application with its own one passes the tokens it issued
// through [WebhookHandlerOptions.Tokens]. Neither address may redirect: the
// bank does not follow redirects.
//
// # Answers
//
// A delivery is checked in this order, and the first check that fails gives
// the answer:
//
//   - the method is POST → 405;
//   - one Authorization header with a bearer token → 401;
//   - one well-formed X-Bank-Signature-Version → 401;
//   - the other X-Bank-* headers are there once and well formed, unless the
//     version is one this SDK does not know → 401;
//   - Tokens returned at least one token → 503;
//   - the bearer token is one of them → 401;
//   - the signature version is one this SDK knows → 503;
//   - the body is within MaxBodyBytes → 413, and arrived whole → 408;
//   - the signature matches one of SigningSecrets → 401;
//   - X-Bank-Timestamp is within 300 s of this server's clock → 503. The
//     specification recommends this window. Keep the clock synchronised:
//     while it is off, no event gets through.
//
// An answer given before the body is read closes the connection.
//
// A verified event is then given to OnEvent, or to OnUnparsed when the SDK
// cannot read it, unless the deduper knows it: 200 when it was processed now
// or before, 500 when the function fails or the deduper returns an unknown
// claim state, 503 when its check fails (a temporary failure) or when the
// event is being processed elsewhere. An unusual Content-Type is only
// reported to OnError.
//
// Per bank support (2026-12-24), the bank makes up to five attempts four
// minutes apart, ignores Retry-After and stops sending when the token
// changes; support did not say which token. Only one signature version is
// in use, and a new one would be announced in advance.
//
// The bank delivers an event again after a timeout, a connection error, a
// 3xx, 408, 429 or 5xx. Any other 4xx is final: the event does not come
// again and has to be found in the statement. The body of a refusal is
// {"error":"…"} with a fixed text, for the bank's support; details go only
// to OnError.
//
// # Amounts
//
// [WebhookPayment.Amount] is a decimal in major units (1500.00 is 1500
// hryvnias), and [WebhookEvent.Type] tells the direction. In the statement
// ([StatementItem.Amount]) amount is an integer in kopiykas, and its sign
// tells the direction. Use [WebhookPayment.AmountMoney], which gives minor
// units.
//
// # Server timeouts
//
// The handler answers after the function returned. When the program stops,
// call http.Server.Shutdown and then [WebhookHandler.WaitForHandlers], with
// a context that lasts 10 s longer than EventTimeout, and give a container a grace
// period longer than that: see the program examples/business-webhook. See
// [WebhookHandlerOptions.BodyTimeout] for the read deadline.
//
// https://corp-api.monobank.ua/docs/#tag/webhooks
type WebhookHandler struct {
	// receiver returns the webhookReceiver, which holds the signing secrets
	// and the keys of payments. It is behind a function and not in a field,
	// because fmt prints the fields of a struct, those of a nested one
	// without asking its Format; of a function it prints the address.
	receiver func() *webhookReceiver
}

// webhookReceiver is what a [WebhookHandler] does and holds.
type webhookReceiver struct {
	bodyTimeout time.Duration
	secrets     []string // a copy of SigningSecrets
	tokens      func(ctx context.Context) ([]string, error)
	onEvent     func(ctx context.Context, event *WebhookEvent) error
	onUnparsed  func(ctx context.Context, u *UnparsedWebhook) error
	onError     func(err error)

	eventTimeout time.Duration
	maxBodyBytes int64

	dedup TokenDeduper // from one of the Dedup options
	// unrecorded holds keys whose event was processed but whose
	// DedupContext.Add, DedupClaim.Complete or DedupToken.Complete failed, so
	// this process does not process them again. Nil with Dedup, which cannot
	// fail.
	unrecorded *MemoryDeduper
	// inflight serializes the events of one payment, so the deduper's check,
	// the function and the record run as a unit, and PENDING and DONE of one
	// payment do not run at once.
	inflight keylock.Map
	// running counts the verified deliveries, for WaitForHandlers.
	running inprogress.Counter
	// memory is the set of the deduper when that is a MemoryDeduper.
	memory *memdedup.Set
}

// NewWebhookHandler validates opts and returns a handler. It does no I/O. A
// refusal matches [ErrInvalidWebhookHandler] and names the field and the
// rule, never the value.
//
//	h, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
//		SigningSecrets: []string{signingSecret},
//		Tokens:         tokenHandler.Tokens, // see NewTokenHandler
//		OnEvent: func(ctx context.Context, e *business.WebhookEvent) error {
//			return queue.Put(ctx, e)
//		},
//		OnUnparsed: func(ctx context.Context, u *business.UnparsedWebhook) error {
//			log.Print(u.Message())
//			return storage.Save(ctx, u.DedupKey(), u.Body)
//		},
//		OnError: func(err error) { log.Print(err) },
//	})
//	if err != nil {
//		return err
//	}
//	http.Handle("POST /webhooks/payments", h)
func NewWebhookHandler(opts WebhookHandlerOptions) (*WebhookHandler, error) {
	rc, err := newWebhookReceiver(&opts)
	if err != nil {
		return nil, err
	}

	return &WebhookHandler{receiver: func() *webhookReceiver { return rc }}, nil
}

func newWebhookReceiver(opts *WebhookHandlerOptions) (*webhookReceiver, error) {
	if err := checkWebhookHandlerOptions(opts); err != nil {
		return nil, err
	}
	rc := &webhookReceiver{
		secrets:      slices.Clone(opts.SigningSecrets),
		tokens:       opts.Tokens,
		onEvent:      opts.OnEvent,
		onUnparsed:   opts.OnUnparsed,
		onError:      opts.OnError,
		eventTimeout: opts.EventTimeout,
		maxBodyBytes: opts.MaxBodyBytes,
		bodyTimeout:  opts.BodyTimeout,
	}
	if rc.eventTimeout <= 0 {
		rc.eventTimeout = defaultWebhookEventTimeout
	}
	if rc.maxBodyBytes <= 0 {
		rc.maxBodyBytes = DefaultWebhookMaxBodyBytes
	}
	switch {
	case opts.DedupContext != nil:
		rc.dedup = recordOnly{opts.DedupContext}
		rc.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	case opts.DedupClaim != nil:
		rc.dedup = untokened{opts.DedupClaim}
		rc.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	case opts.DedupToken != nil:
		rc.dedup = opts.DedupToken
		rc.memory = memorySet(opts.DedupToken)
		rc.unrecorded = NewMemoryDeduper(unrecordedCapacity)
	case opts.Dedup != nil:
		rc.dedup = recordOnly{legacyDeduper{opts.Dedup}}
		rc.memory = memorySet(opts.Dedup)
	default:
		own := NewMemoryDeduper(0)
		rc.dedup = recordOnly{legacyDeduper{own}}
		rc.memory = memorySet(own)
	}
	if rc.memory != nil {
		rc.memory.Watch(repeatWindow)
	}

	return rc, nil
}

func checkWebhookHandlerOptions(opts *WebhookHandlerOptions) error {
	invalid := func(field, rule string) error {
		return fmt.Errorf("%w: %s: %s", ErrInvalidWebhookHandler, field, rule)
	}
	if len(opts.SigningSecrets) == 0 {
		return invalid("SigningSecrets", "the list is empty")
	}
	for i, secret := range opts.SigningSecrets {
		field := fmt.Sprintf("SigningSecrets[%d]", i)
		if strings.TrimSpace(secret) == "" {
			return invalid(field, "it is empty or blank")
		}
		if !utf8.ValidString(secret) {
			return invalid(field, "it is not valid UTF-8")
		}
	}
	switch {
	case opts.Tokens == nil:
		return invalid("Tokens", "it is required")
	case opts.OnEvent == nil:
		return invalid("OnEvent", "it is required")
	case opts.OnUnparsed == nil:
		return invalid("OnUnparsed", "it is required")
	}
	set := 0
	for _, ok := range []bool{opts.Dedup != nil, opts.DedupContext != nil, opts.DedupClaim != nil, opts.DedupToken != nil} {
		if ok {
			set++
		}
	}
	if set > 1 {
		return invalid("Dedup, DedupContext, DedupClaim, DedupToken", "set at most one of them")
	}

	return nil
}

// webhookProblem is an answer other than 200. text goes to the bank and is
// fixed; err goes to OnError and may be nil.
type webhookProblem struct {
	status int
	text   string
	err    error
}

// webhookRefused turns the error of a check into an answer. The text is that
// of the exported error, without the detail: the difference between the
// clocks is for the application's log only.
func webhookRefused(err error) *webhookProblem {
	rejection, ok := errors.AsType[*webhookRejection](err)
	if !ok {
		return &webhookProblem{http.StatusInternalServerError, "webhook check failed", err}
	}

	return &webhookProblem{rejection.status, strings.TrimPrefix(rejection.kind.Error(), "business: "), err}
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
	if h.receiver == nil {
		return nil // a WebhookHandler{} processes nothing
	}

	return h.receiver().running.Wait(ctx, "business")
}

// ServeHTTP implements http.Handler.
func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var bodyTimeout time.Duration
	var onError func(error)
	if h.receiver != nil {
		bodyTimeout, onError = h.receiver().bodyTimeout, h.receiver().onError
	}
	reader := bodyread.Begin(w, r, bodyTimeout)
	apphook.Serve(onError, "business", func() { h.serve(w, r, reader) })
}

func (h *WebhookHandler) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	var problem *webhookProblem
	switch {
	case r.Method != http.MethodPost:
		w.Header().Set("Allow", http.MethodPost)
		problem = &webhookProblem{http.StatusMethodNotAllowed, "method not allowed", nil}
	case h.receiver == nil:
		// A WebhookHandler{} has nothing to verify with, and no OnError.
		problem = &webhookProblem{http.StatusServiceUnavailable, "webhook handler is not ready", nil}
	default:
		problem = h.receiver().receive(r, reader)
	}
	if problem == nil {
		w.WriteHeader(http.StatusOK)

		return
	}
	writeWebhookProblem(w, problem)
}

// writeWebhookProblem answers with a refusal; [TokenHandler] uses it too.
func writeWebhookProblem(w http.ResponseWriter, problem *webhookProblem) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(problem.status)
	// The bank may have hung up, and there is nobody else to tell.
	_ = json.NewEncoder(w).Encode(struct {
		Error string `json:"error"`
	}{problem.text})
}

// receive answers a POST; nil means 200.
func (rc *webhookReceiver) receive(r *http.Request, reader *bodyread.Body) *webhookProblem {
	// The wait for Tokens starts here, and the one for another delivery of
	// the payment ends 3 s after this.
	arrived := time.Now()
	event, unparsed, body, problem := rc.accept(r, reader)
	if problem != nil {
		rc.report(problem.err)

		return problem
	}
	defer rc.running.Begin()()
	seen := lookAtWebhook(webhookDelivery(r.Header, body), event, unparsed)
	switch {
	case unparsed != nil:
		key := unparsed.DedupKey()
		problem = rc.deliver(r, arrived, key, key, "OnUnparsed", func(ctx context.Context) error {
			return rc.onUnparsed(ctx, unparsed)
		})
	default:
		problem = rc.deliver(r, arrived, event.Payment.ID, event.DedupKey(), "OnEvent", func(ctx context.Context) error {
			return rc.onEvent(ctx, event)
		})
	}
	if problem == nil {
		seen.Answered(http.StatusOK)

		return nil
	}
	rc.report(problem.err)
	seen.Answered(problem.status)

	return problem
}

// accept verifies a delivery and reads it, as an event or as an
// UnparsedWebhook. The form of the headers comes first: it needs neither the
// application's Tokens nor the body, which is buffered last. The
// time comes after the signature: its 503 asks the bank to repeat, which
// only makes sense for a genuine delivery.
func (rc *webhookReceiver) accept(r *http.Request, reader *bodyread.Body) (
	event *WebhookEvent, unparsed *UnparsedWebhook, body []byte, problem *webhookProblem,
) {
	bearer, err := webhookBearer(r.Header)
	if err != nil {
		return nil, nil, nil, webhookRefused(err)
	}
	headers, headersErr := parseWebhookHeaders(r.Header)
	// The 503 for an unknown version asks the bank to repeat the delivery, so
	// it waits for the token.
	if headersErr != nil && !errors.Is(headersErr, ErrWebhookVersion) {
		return nil, nil, nil, webhookRefused(headersErr)
	}
	inForce, problem := rc.tokensInForce(r.Context())
	if problem != nil {
		return nil, nil, nil, problem
	}
	if err = checkWebhookToken(bearer, inForce); err != nil {
		return nil, nil, nil, webhookRefused(err)
	}
	if text := webhookContentTypeProblem(r.Header); text != "" {
		rc.report(errors.New("business: unusual webhook delivery, not refused for it: " + text))
	}
	if headersErr != nil {
		return nil, nil, nil, webhookRefused(headersErr)
	}
	body, problem = rc.readWebhookBody(reader)
	if problem != nil {
		return nil, nil, nil, problem
	}
	if err = checkWebhookSignature(rc.secrets, headers, body); err != nil {
		return nil, nil, nil, webhookRefused(err)
	}
	if err = checkWebhookTime(headers.sentAt, time.Now()); err != nil {
		return nil, nil, nil, webhookRefused(err)
	}
	event, unparsed = parseWebhookEvent(headers, body)

	return event, unparsed, body, nil
}

// tokensInForce asks the application for its tokens. Without any, the answer
// is 503 and not the 401 of checkWebhookToken, which is final: an empty list
// says that the tokens are lost, not that this one is wrong.
func (rc *webhookReceiver) tokensInForce(ctx context.Context) ([]string, *webhookProblem) {
	const text = "access tokens are not available"
	ctx, cancel := context.WithTimeout(ctx, webhookTokensTimeout)
	defer cancel()
	inForce, err := rc.tokens(ctx)
	if err != nil {
		return nil, &webhookProblem{http.StatusServiceUnavailable, text, fmt.Errorf("business: webhook Tokens: %w", err)}
	}
	if !slices.ContainsFunc(inForce, func(t string) bool { return t != "" }) {
		return nil, &webhookProblem{http.StatusServiceUnavailable, text, errors.New("business: webhook Tokens returned no token")}
	}

	return inForce, nil
}

// readWebhookBody reads the body into a buffer of its own, never a shared
// one: UnparsedWebhook.Body is that buffer and the application may keep it.
func (rc *webhookReceiver) readWebhookBody(reader *bodyread.Body) ([]byte, *webhookProblem) {
	body, err := reader.Read(rc.maxBodyBytes)
	if err == nil {
		return body, nil
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return nil, &webhookProblem{
			http.StatusRequestEntityTooLarge, "request body too large",
			fmt.Errorf("business: webhook refused: %w", err),
		}
	}

	// 408 and not 400: the bank repeats only the former.
	return nil, &webhookProblem{http.StatusRequestTimeout, "request body did not arrive whole", fmt.Errorf("business: webhook refused: %w", err)}
}

// deliver runs the caller's function run (called name in errors) for a
// verified event, with the deduper around it. Events that share lockKey run
// one at a time; key is the event's own.
//
// Waiting for the lock ends 3 s after the delivery arrived, or with the
// request's context, so a delivery the bank gave up on stops waiting. From the
// deduper's check on nothing ends with the request: once a delivery holds the
// key, the bank hanging up cannot leave it claimed but neither completed nor
// released.
func (rc *webhookReceiver) deliver(
	r *http.Request, arrived time.Time, lockKey, key, name string, run func(ctx context.Context) error,
) *webhookProblem {
	unlock, err := rc.inflight.LockWithin(r.Context(), lockKey, keylock.Left(arrived))
	if err != nil {
		return &webhookProblem{
			http.StatusServiceUnavailable, "another delivery of the payment is in progress",
			fmt.Errorf("business: wait for another webhook delivery of the same payment: %w", err),
		}
	}
	// Deferred so that a panicking function still releases the payment.
	defer unlock()
	if rc.unrecorded != nil && rc.unrecorded.Has(key) {
		// Already processed here; only the store missed it.
		return nil
	}
	token, acquired, problem := rc.claim(r.Context(), key)
	if !acquired {
		return problem
	}

	succeeded := false
	// Deferred so that a panicking function releases the key too; registered
	// after unlock, so it runs first and a waiter sees the key released.
	defer func() {
		if succeeded {
			return
		}
		if err := rc.record(r.Context(), rc.dedup.Release, key, token); err != nil {
			rc.report(fmt.Errorf("business: webhook dedup release: %w", err))
		}
	}()
	// Made here, so the function has all of EventTimeout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), rc.eventTimeout)
	defer cancel()
	if err = run(ctx); err != nil {
		return &webhookProblem{
			http.StatusInternalServerError, "the event was not processed",
			fmt.Errorf("business: webhook %s: %w", name, err),
		}
	}
	succeeded = true
	if err = rc.record(ctx, rc.dedup.Complete, key, token); err != nil {
		// The event is processed; an error answer would only bring it back.
		// The key is kept before the report, in case OnError panics.
		if rc.unrecorded != nil {
			rc.unrecorded.Add(key)
		}
		rc.report(fmt.Errorf("business: webhook dedup record: %w", err))
	}
	rc.reportForgotten()

	return nil
}

// claim reports whether this delivery now holds key and runs the function.
// If not, problem is the answer, nil for an event already processed.
func (rc *webhookReceiver) claim(ctx context.Context, key string) (token string, acquired bool, problem *webhookProblem) {
	const failed = "the event could not be checked for a repeat"
	state, token, err := dedupclaim.Claim(ctx, rc.dedup, key)
	if err != nil {
		// A later delivery is better than handling a payment twice. 503,
		// because a store that cannot answer now is a temporary failure.
		return "", false, &webhookProblem{
			http.StatusServiceUnavailable, failed, fmt.Errorf("business: webhook dedup check: %w", err),
		}
	}
	switch state {
	case ClaimAcquired:
		return token, true, nil
	case ClaimDone:
		return "", false, nil
	case ClaimBusy:
		return "", false, &webhookProblem{
			http.StatusServiceUnavailable, "the event is being processed",
			errors.New("business: the webhook event is being processed elsewhere"),
		}
	default:
		return "", false, &webhookProblem{
			http.StatusInternalServerError, failed,
			fmt.Errorf("business: webhook dedup check: unknown claim state %d", state),
		}
	}
}

// record calls Complete or Release with a time limit of its own, not what is
// left of EventTimeout, so a function that used it up is still recorded.
func (rc *webhookReceiver) record(ctx context.Context, call func(context.Context, string, string) error, key, token string,
) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dedupRecordTimeout)
	defer cancel()

	return call(ctx, key, token)
}

func (rc *webhookReceiver) report(err error) {
	apphook.Report(rc.onError, err)
}

// reportForgotten tells OnError when the MemoryDeduper forgot a key that a
// repeat may still need.
func (rc *webhookReceiver) reportForgotten() {
	if rc.memory != nil && rc.memory.ForgotTooEarly() {
		rc.report(errors.New("business: the in-memory deduper is full and forgot a key used less than 20 minutes ago, " +
			"so a repeat of that event would run again: raise the capacity of NewMemoryDeduper or use a store"))
	}
}
