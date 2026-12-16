package webhook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
)

// DefaultMaxBodyBytes is the cap on webhook body size used when
// [Options.MaxBodyBytes] is not set. Real Mono payloads are tens of
// KB; 1 MiB leaves headroom and guards against OOM when an attacker
// posts a gigabyte body to your webhook URL.
const DefaultMaxBodyBytes = 1 << 20

// KeyProvider is anything that knows how to return the bank's current
// public key. [bank.Client] implements it; in tests, plug in a fake.
type KeyProvider interface {
	ServerKey(ctx context.Context) (*bank.ServerKey, error)
}

// Options configures [NewHandler].
type Options struct {
	// Keys is required. The handler calls Keys.ServerKey at startup
	// to load the current bank public key, and again whenever an
	// incoming X-Key-Id stops matching the cached one (i.e. Mono
	// rotated the key).
	//
	// Refreshes are coalesced (one call for a burst of concurrent
	// requests) and throttled: after a successful call the next one
	// may start 30 s later, after a failed one 5 s later. Each call is
	// bounded by 3 s and is not cancelled when the request that
	// started it goes away; a request stops waiting for it when the
	// request's own context ends.
	Keys KeyProvider

	// OnEvent is required. It receives the verified and parsed
	// payload. If it returns a non-nil error, the handler responds
	// 500 and Mono retries delivery; nil → 200 (ack).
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

	// OnError is optional. It is invoked for internal failures the
	// handler cannot surface through the HTTP response (for example,
	// a key-refresh failure). Use for logging / metrics.
	OnError func(err error)

	// Dedup is optional. When set, the handler consults it before
	// OnEvent and skips duplicates (responding 200 so Mono stops
	// retrying). Without a deduper, an event OnEvent processed
	// successfully but for which the client did not get a 200 in
	// time will be processed twice.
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
	// idempotent, or use a deduper that can claim an id atomically
	// across replicas, if that matters.
	Dedup Deduper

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
//     статус-кодом 200".
//   - POST reads the body, verifies X-Sign against the cached key
//     (calling [KeyProvider.ServerKey] again if X-Key-Id changed),
//     parses the payload and runs OnEvent. Bad signature → 401;
//     malformed body → 400; body too large → 413; OnEvent returned an
//     error → 500; otherwise 200.
//
// Any answer other than 200 within 5 s counts as a failed delivery.
// Per the spec Mono retries after 60 and 600 s, and if the third
// attempt also fails "функція буде вимкнута": the webhook is switched
// off and must be set again (personal.Client.SetWebHook). So every
// non-200 status above, including a 401 for a signature the handler
// cannot verify, moves the subscription toward being disabled.
//
// Mounts on any router: net/http, chi, gin via http.HandlerFunc — it
// is a regular http.Handler.
type Handler struct {
	opts         Options
	maxBodyBytes int64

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
)

// NewHandler validates opts and warms the key cache (it
// synchronously fetches the server key via Keys.ServerKey). The fetch
// is bounded by 3 s; ctx can shorten the wait further. The handler is
// not usable without the initial key.
func NewHandler(ctx context.Context, opts Options) (*Handler, error) {
	if opts.Keys == nil {
		return nil, ErrNilKeyProvider
	}
	if opts.OnEvent == nil {
		return nil, ErrNilOnEvent
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	h := &Handler{opts: opts, maxBodyBytes: maxBody}
	if err := h.keys.Warm(ctx, h.fetchKey); err != nil {
		return nil, fmt.Errorf("initial ServerKey fetch: %w", err)
	}
	return h, nil
}

// KeyID returns the cached server-key identifier. Handy for
// diagnostics/metrics (to see how often the key rotates).
func (h *Handler) KeyID() string {
	if k := h.keys.Get(); k != nil {
		return k.ID
	}

	return ""
}

func (h *Handler) fetchKey(ctx context.Context) (*bank.ServerKey, error) {
	return h.opts.Keys.ServerKey(ctx)
}

func (h *Handler) currentKey() *bank.ServerKey {
	return h.keys.Get()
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

	limited := http.MaxBytesReader(w, r.Body, h.maxBodyBytes)
	body, err := io.ReadAll(limited)
	if err != nil {
		// MaxBytesReader returns *http.MaxBytesError on overflow.
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}

	key := h.currentKey()
	if key == nil {
		// Guard against constructing Handler{} directly (without
		// NewHandler) — verification is impossible without a key.
		h.reportError(errors.New("ServerKey not loaded"))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)
		return
	}
	if incomingKeyID := r.Header.Get("X-Key-Id"); incomingKeyID != "" && incomingKeyID != key.ID {
		if rerr := h.keys.Refresh(r.Context(), h.fetchKey); rerr != nil {
			h.reportError(fmt.Errorf("refresh ServerKey on X-Key-Id mismatch: %w", rerr))
		} else if k := h.currentKey(); k != nil {
			key = k
		}
	}

	if err := Verify(key.PubKey, body, r.Header.Get("X-Sign")); err != nil {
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

// deliver runs OnEvent for a verified event, consulting Dedup around
// it. With a deduper, deliveries that share a transaction id are
// serialized within this process: a duplicate that arrives while the
// first is still in OnEvent waits, then sees the id recorded and acks
// without running OnEvent; if the first failed, the duplicate runs it.
func (h *Handler) deliver(w http.ResponseWriter, r *http.Request, event *Response) {
	id := event.Data.Transaction.ID
	dedup := h.opts.Dedup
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

	if dedup != nil {
		unlock, err := h.inflight.Lock(r.Context(), id)
		if err != nil {
			h.reportError(fmt.Errorf("wait for a concurrent delivery of the same event: %w", err))
			http.Error(w, "concurrent delivery in progress", http.StatusServiceUnavailable)

			return
		}
		// Deferred so a panicking OnEvent still releases the id.
		defer unlock()
		if dedup.Has(id) {
			w.WriteHeader(http.StatusOK)

			return
		}
	}

	if err := h.opts.OnEvent(r.Context(), event); err != nil {
		h.reportError(fmt.Errorf("OnEvent: %w", err))
		// Non-200 → Mono retries (after 60 s and 600 s, then disables the
		// webhook). We deliberately do NOT mark id as seen — let the
		// retry actually run OnEvent again.
		http.Error(w, "callback failed", http.StatusInternalServerError)
		return
	}
	if dedup != nil {
		dedup.Add(id)
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) reportError(err error) {
	if h.opts.OnError != nil {
		h.opts.OnError(err)
	}
}
