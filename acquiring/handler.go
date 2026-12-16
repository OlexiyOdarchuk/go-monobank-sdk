package acquiring

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
)

// DefaultMaxBodyBytes caps the webhook body when
// [WebhookHandlerOptions.MaxBodyBytes] is unset. Real acquiring
// payloads are a few KB; 1 MiB leaves ample headroom and guards
// against an attacker posting a giant body to the public webhook URL.
const DefaultMaxBodyBytes = 1 << 20

// PubKeyProvider is anything that can return the merchant's current
// acquiring public key (the response of GET /api/merchant/pubkey).
// *[Client] implements it; tests can plug in a fake.
type PubKeyProvider interface {
	PubKey(ctx context.Context) (*ServerKey, error)
}

// WebhookHandlerOptions configures [NewWebhookHandler].
type WebhookHandlerOptions struct {
	// Keys is required. The handler calls Keys.PubKey at startup to
	// load and parse the current key, and again (throttled) whenever a
	// signature fails to verify — the documented way to pick up a
	// rotated key.
	//
	// Refreshes are coalesced (one call for a burst of concurrent
	// requests) and throttled: after a successful call the next one
	// may start 30 s later, after a failed one 5 s later. Each call is
	// bounded by 3 s and is not cancelled when the request that
	// started it goes away; a request stops waiting for it when the
	// request's own context ends.
	Keys PubKeyProvider

	// OnEvent is required. It receives the verified, parsed invoice
	// state (the same shape as [Client.InvoiceStatus]). Returning a
	// non-nil error makes the handler respond 500 so Mono retries (up
	// to three more times; the docs give no timing); nil → 200 (ack).
	// Events may arrive out of order — compare modifiedDate with what
	// you stored before applying a state (see [ParseWebhook]).
	OnEvent func(ctx context.Context, inv *InvoiceStatusResponse) error

	// Dedup is optional but strongly recommended. When set, the
	// handler skips events whose [DedupKey] was already processed,
	// acking 200 so Mono stops retrying. Use a PERSISTENT deduper in
	// production; the in-memory [NewMemoryDeduper] loses state on
	// restart and re-opens the replay window.
	//
	// Concurrent deliveries with the same [DedupKey] are serialized
	// within this WebhookHandler: the second waits for the first to
	// finish, then checks Has again, so OnEvent runs once. If the second
	// request's context ends while it waits, it is answered 503 (and
	// OnError is called), so Mono delivers it again later. This does
	// not extend across processes: with
	// several replicas, two of them can still receive the same event at
	// once and both run OnEvent. Make OnEvent idempotent, or use a
	// deduper that can claim a key atomically across replicas, if that
	// matters.
	Dedup Deduper

	// MaxAge, when > 0, rejects payloads whose modifiedDate is older
	// than MaxAge (via [VerifyWebhookFresh]) — a cheap replay
	// mitigation. Leave room for Mono's own retries, whose timing is
	// undocumented; ~15 minutes is a starting point. Zero disables the
	// check.
	MaxAge time.Duration

	// OnError is optional. It receives internal failures the handler
	// cannot surface in the HTTP response (key-refresh failure, parse
	// failure, an empty invoiceId). Use for logging/metrics.
	OnError func(err error)

	// MaxBodyBytes bounds the request body. 0 or negative falls back
	// to [DefaultMaxBodyBytes]. On overflow the handler responds 413.
	MaxBodyBytes int64
}

// WebhookHandler is a ready http.Handler for acquiring webhooks.
//
//   - GET returns 200. The acquiring docs describe no GET request to
//     the webhook URL; this is a harmless convenience for health
//     checks.
//   - POST reads the body (size-capped), verifies X-Sign against the
//     cached key (refetching the key once, throttled, if the first
//     verify fails), optionally enforces freshness, parses the
//     invoice state, filters duplicates via Dedup, and runs OnEvent.
//     Bad signature → 401; stale → 401; malformed body → 400;
//     oversized body → 413; OnEvent error → 500; otherwise 200.
//
// Mono retries any non-200 answer up to three more times, so every
// rejection above is followed by redeliveries of the same body.
//
// It is a plain http.Handler — mount it on net/http, chi, gin, etc.
type WebhookHandler struct {
	opts         WebhookHandlerOptions
	maxBodyBytes int64

	keys keycache.Cache[ecdsa.PublicKey]
	// inflight serializes deliveries that share a DedupKey, so the
	// Dedup check, OnEvent and the Dedup record run as a unit.
	inflight keylock.Map
}

// WebhookHandler configuration errors.
var (
	// ErrNilKeyProvider indicates that Options.Keys is not set.
	ErrNilKeyProvider = errors.New("acquiring: WebhookHandlerOptions.Keys is required")
	// ErrNilOnEvent indicates that Options.OnEvent is not set.
	ErrNilOnEvent = errors.New("acquiring: WebhookHandlerOptions.OnEvent is required")
)

// NewWebhookHandler validates opts and warms the key cache by
// synchronously fetching and parsing the merchant public key. The
// handler is unusable without that key, so the initial fetch is part
// of construction. The fetch is bounded by 3 s; ctx can shorten the
// wait further.
func NewWebhookHandler(ctx context.Context, opts WebhookHandlerOptions) (*WebhookHandler, error) {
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
	h := &WebhookHandler{opts: opts, maxBodyBytes: maxBody}
	if err := h.keys.Warm(ctx, h.fetchKey); err != nil {
		return nil, fmt.Errorf("initial PubKey fetch: %w", err)
	}
	return h, nil
}

func (h *WebhookHandler) fetchKey(ctx context.Context) (*ecdsa.PublicKey, error) {
	sk, err := h.opts.Keys.PubKey(ctx)
	if err != nil {
		return nil, err
	}

	return sk.Public()
}

func (h *WebhookHandler) currentKey() *ecdsa.PublicKey {
	return h.keys.Get()
}

// ServeHTTP implements http.Handler.
func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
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
		// Guard against a zero-value WebhookHandler{} built without
		// NewWebhookHandler.
		h.reportError(errors.New("acquiring: PubKey not loaded"))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)
		return
	}

	xSign := r.Header.Get("X-Sign")
	if err := h.verify(r.Context(), key, body, xSign); err != nil {
		if errors.Is(err, ErrWebhookStale) {
			http.Error(w, "stale webhook", http.StatusUnauthorized)
			return
		}
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	inv, err := ParseWebhook(body)
	if err != nil {
		h.reportError(fmt.Errorf("parse webhook: %w", err))
		http.Error(w, "malformed payload", http.StatusBadRequest)
		return
	}

	h.deliver(w, r, inv)
}

// deliver runs OnEvent for a verified invoice state, consulting Dedup
// around it. With a deduper, deliveries that share a [DedupKey] are
// serialized within this process: a duplicate that arrives while the
// first is still in OnEvent waits, then sees the key recorded and acks
// without running OnEvent; if the first failed, the duplicate runs it.
func (h *WebhookHandler) deliver(w http.ResponseWriter, r *http.Request, inv *InvoiceStatusResponse) {
	dkey := DedupKey(inv)
	dedup := h.opts.Dedup
	if dkey == "" {
		h.reportError(errors.New("acquiring: empty invoiceId, dedup skipped"))
		dedup = nil
	}

	if dedup != nil {
		unlock, err := h.inflight.Lock(r.Context(), dkey)
		if err != nil {
			h.reportError(fmt.Errorf("acquiring: wait for a concurrent delivery of the same event: %w", err))
			http.Error(w, "concurrent delivery in progress", http.StatusServiceUnavailable)

			return
		}
		// Deferred so a panicking OnEvent still releases the key.
		defer unlock()
		if dedup.Has(dkey) {
			w.WriteHeader(http.StatusOK)

			return
		}
	}

	if err := h.opts.OnEvent(r.Context(), inv); err != nil {
		h.reportError(fmt.Errorf("OnEvent: %w", err))
		// 5xx → Mono retries. Deliberately do NOT mark the key as
		// seen, so the retry actually runs OnEvent again.
		http.Error(w, "callback failed", http.StatusInternalServerError)
		return
	}
	if dedup != nil {
		dedup.Add(dkey)
	}
	w.WriteHeader(http.StatusOK)
}

// verify checks the signature against the cached key; on failure it
// refetches the key once (throttled) and retries — the docs advise
// requesting a new key when verification with the current one stops
// working. When MaxAge is set, it then enforces
// freshness on the parsed modifiedDate.
func (h *WebhookHandler) verify(ctx context.Context, key *ecdsa.PublicKey, body []byte, xSign string) error {
	err := VerifyWebhook(key, body, xSign)
	if errors.Is(err, ErrBadSignature) {
		if rerr := h.keys.Refresh(ctx, h.fetchKey); rerr != nil {
			h.reportError(fmt.Errorf("refresh PubKey after bad signature: %w", rerr))
		} else if k := h.currentKey(); k != nil && k != key {
			key, err = k, VerifyWebhook(k, body, xSign)
		}
	}
	if err != nil {
		return err
	}
	if h.opts.MaxAge > 0 {
		// Signature already verified above; reuse the fresh check's
		// timestamp logic without re-running the (cheap) crypto.
		return VerifyWebhookFresh(key, body, xSign, h.opts.MaxAge)
	}
	return nil
}

func (h *WebhookHandler) reportError(err error) {
	if h.opts.OnError != nil {
		h.opts.OnError(err)
	}
}
