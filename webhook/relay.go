package webhook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/dedupclaim"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relayseal"
)

// DefaultMaxEventAge is the [Options.MaxEventAge] of a handler with a
// [Options.Relay] when MaxEventAge is not set: 24 h.
const DefaultMaxEventAge = 24 * time.Hour

var (
	// ErrShuttingDown is returned by [Relay.Forward], and reported to
	// [Options.OnError], when the relay is stopping. The handler then
	// answers 503, so the bank delivers the event again later.
	ErrShuttingDown = errors.New("webhook: the relay is shutting down")
	// ErrEventTooOld is reported to [Options.OnError] for an event older
	// than [Options.MaxEventAge]. The handler answers it 200 and does
	// nothing else with it.
	ErrEventTooOld = errors.New("webhook: event older than MaxEventAge")
)

// Relay passes verified events on to other programs: [Options.Relay].
// relay.New in the webhook/relay package returns one; see that package
// for what it does. The interface is sealed: only this module implements
// it. To pass events on in your own way, do it in OnEvent (and
// OnUnknownType, OnPayment, OnUnparsed, OnOtherAccount).
//
// The handler's [Options.Accounts] does not limit what is relayed: the
// relay applies its own account rule.
//
// The handler calls Stopping at the start of every POST and answers 503 while
// it returns true. For each verified, new event it calls Forward once, before
// OnEvent or any other function of the caller; unless [Options.NoDedup] is
// set, after the event's id is claimed, so a delivery already processed is
// not given to Forward. The relay of relay.New is told of it apart, and
// passes it on only if it did not because of X-Mono-Relay-Hops. A nil error
// lets the handler go on. An error wrapping [ErrShuttingDown] is answered
// 503, and so is one from the relay's record store when it cannot be asked,
// also because the time it shares with the deduper's check is over, or one
// for the end of the 3 s since the delivery arrived while Forward waited for
// a concurrent delivery of the same event (each a temporary failure); any
// other error is answered 500. In each case the caller's function is not
// called and the id's claim is released, so the bank delivers the event
// again. A signed body that [Parse] refuses is given to Forward too, with a
// nil Event, unless it is older than MaxEventAge; its id for the deduper is
// the SHA-256 of the body (see [Options.OnUnparsed]).
//
// Forward runs inside the bank's 5 s and must not wait for the
// targets. Its context does not end with the request, nor after
// [Options.EventTimeout], which is for OnEvent alone.
type Relay interface {
	// Stopping reports whether the relay no longer accepts events.
	Stopping() bool
	// Forward passes d on to the relay's targets.
	Forward(ctx context.Context, d *RelayDelivery) error
	// Sealed does nothing. Its parameter type is internal to this module,
	// so no package outside it can implement Relay.
	Sealed(relayseal.Seal)
}

// RelayDelivery is a verified delivery, as the handler gives it to
// [Relay.Forward].
//
// [RelayDelivery.LogValue] and [RelayDelivery.Format] show only the
// event's type, the body's size and when it arrived: the body carries
// personal data.
type RelayDelivery struct {
	// Header holds the request's headers as they came: X-Sign, X-Key-Id
	// and, from an upstream relay, X-Mono-Relay-Hops. A copy.
	Header http.Header
	// Body is the request's body, byte for byte; X-Sign verifies it. A
	// relay keeps its own copy if it needs one after Forward returns.
	Body []byte
	// Event is the parsed body, or nil when its type is not one the SDK
	// knows ([ErrUnknownType]) or [Parse] refused it. For a body that Parse
	// refuses only because a key is repeated it is not nil, and has the last
	// value of that key.
	Event *Response
	// Arrived is when the handler took up the request. The bank hangs up
	// 5 s after it sent the request, so waits inside Forward count from
	// here.
	Arrived time.Time
}

// LogValue implements [slog.LogValuer]: the event's type, the body's
// size and the arrival time, never the body or the headers.
func (d RelayDelivery) LogValue() slog.Value {
	typ := ""
	if d.Event != nil {
		typ = d.Event.Type
	}

	return slog.GroupValue(
		slog.String("type", typ),
		slog.Int("bodyBytes", len(d.Body)),
		slog.Time("arrived", d.Arrived),
	)
}

// Format prints, for every verb, the masked view that
// [RelayDelivery.LogValue] gives slog.
func (d RelayDelivery) Format(s fmt.State, verb rune) { redact.Format(s, verb, d.LogValue()) }

// maxEventAge is the age check a handler built from opts runs: 0 is
// none.
func maxEventAge(opts *Options) time.Duration {
	switch {
	case opts.MaxEventAge > 0:
		return opts.MaxEventAge
	case opts.Relay != nil:
		return DefaultMaxEventAge
	default:
		return 0
	}
}

// eventTime is the time an event carries: statementItem.time for a
// StatementItem the SDK parsed; otherwise data.statementItem.time, or
// data.time when that is not an integer (missing, null, repeated, 1e400),
// in Unix seconds,
// read from the body as monobank-rs reads it (internal/eventjson: only
// the grammar is checked, so a broken value elsewhere does not hide the
// time). ok is false when there is none.
func eventTime(event *Response, body []byte) (t time.Time, ok bool) {
	if event != nil && event.Type == TypeStatementItem {
		t := event.Data.Transaction.Time.Time

		return t, !t.IsZero()
	}
	root, ok := eventjson.Read(body)
	if !ok {
		return time.Time{}, false
	}
	data := eventjson.Once(root, "data")
	sec, ok := eventjson.Int64(eventjson.Once(eventjson.Once(data, "statementItem"), "time"))
	if !ok {
		sec, ok = eventjson.Int64(eventjson.Once(data, "time"))
	}
	if !ok {
		return time.Time{}, false
	}

	return time.Unix(sec, 0), true
}

// tooOld reports whether the event is older than the handler's
// MaxEventAge. An event without a time cannot be checked; the deduper
// still keeps its redeliveries out for as long as it remembers the id.
func (h *Handler) tooOld(event *Response, body []byte) bool {
	if h.maxEventAge <= 0 {
		return false
	}
	t, ok := eventTime(event, body)

	return ok && time.Since(t) > h.maxEventAge
}

// repeatForwarder is a relay that takes events processed before too. It is
// apart from [Relay], so a type that embeds *relay.Relay and has a Forward of
// its own gets only new events there.
type repeatForwarder interface {
	ForwardRepeat(ctx context.Context, _ relayseal.Seal, d *RelayDelivery) error
}

// relay gives a verified event to Options.Relay, a repeat to its
// ForwardRepeat if it has one. It returns true when
// the handler may go on; otherwise it has answered the request. The request
// ending does not stop Forward, whose waits have limits of their own.
func (h *Handler) relay(w http.ResponseWriter, r *http.Request, event *Response, body []byte, arrived time.Time, repeat bool) bool {
	if h.opts.Relay == nil {
		return true
	}
	forward := h.opts.Relay.Forward
	if repeat {
		again, ok := h.opts.Relay.(repeatForwarder)
		if !ok {
			return true
		}
		forward = func(ctx context.Context, d *RelayDelivery) error {
			return again.ForwardRepeat(ctx, relayseal.Seal{}, d)
		}
	}
	// A Forward that keeps its context for later does not keep the limit of
	// this delivery's store calls.
	defer dedupclaim.Close(r.Context())
	err := forward(context.WithoutCancel(r.Context()), &RelayDelivery{
		Header:  r.Header.Clone(),
		Body:    body,
		Event:   event,
		Arrived: arrived,
	})
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrShuttingDown):
		h.reportError(fmt.Errorf("webhook: rejected delivery: %w", err))
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
	case isTemporary(err):
		// A store that cannot answer now: the bank's repeat can succeed.
		h.reportError(fmt.Errorf("webhook: relay: %w", err))
		http.Error(w, "relay failed", http.StatusServiceUnavailable)
	default:
		h.reportError(fmt.Errorf("webhook: relay: %w", err))
		http.Error(w, "relay failed", http.StatusInternalServerError)
	}

	return false
}

// isTemporary reports whether the relay marked err as a failure that
// passes by itself.
func isTemporary(err error) bool {
	_, ok := errors.AsType[*relayseal.Temporary](err)

	return ok
}
