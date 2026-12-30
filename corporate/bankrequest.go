package corporate

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
)

// Errors of [VerifyBankSignature] and [BankRequestHandler].
var (
	// ErrBankSignatureInvalid indicates that X-Sign does not verify over the
	// body with the bank key.
	ErrBankSignatureInvalid = errors.New("corporate: signature of the bank's request is invalid")
	// ErrBankSignatureEncoding indicates that X-Sign is not base64 of a
	// 64-byte r||s signature.
	ErrBankSignatureEncoding = errors.New("corporate: X-Sign is not base64 of a 64-byte r||s signature")
	// ErrBankSignatureMissing indicates that the request has no X-Sign.
	ErrBankSignatureMissing = errors.New("corporate: X-Sign is missing")
	// ErrBankKeyIDMismatch indicates that X-Key-Id is not the id of the
	// bank key the request is checked with. A request without X-Key-Id
	// gets this error too.
	ErrBankKeyIDMismatch = errors.New("corporate: X-Key-Id does not match the bank key")
	// ErrBankPubKeyMissing indicates a nil bank key.
	ErrBankPubKeyMissing = errors.New("corporate: missing bank public key")
)

// rawSignatureLen is the length of the signature in X-Sign: r and s,
// 32 bytes each.
const rawSignatureLen = 64

// VerifyBankSignature checks an event the bank sent to your corporate
// webhook ([Client.SetWebHook]). keyID and xSign are the request's
// X-Key-Id and X-Sign headers, body is the request body exactly as
// received, and key is the bank key from GET /bank/sync
// ([bank.Client.ServerKey]).
//
// It is not for the request to a monoKEP callbackUrl
// ([SignatureCreateRequest.CallbackURL]). The spec (v261113) does not
// mention a signature; monobank staff said in the developer chat on
// 2026-12-14 that the callback carries no X-Key-Id or X-Sign. Serve it
// with [SignatureCallbackHandler].
//
// It follows the steps the corporate spec (v261113) gives under GET
// /bank/sync: X-Key-Id must equal the key's serverKeyId, and X-Sign is
// base64 of a 64-byte ECDSA secp256k1 signature (r, then s, 32 bytes
// each) over the SHA-256 of the body. A DER signature is refused: the
// spec names only the 64-byte form.
//
// It returns nil only for a valid signature; otherwise
// [ErrBankPubKeyMissing], [ErrBankKeyIDMismatch], [ErrBankSignatureMissing],
// [ErrBankSignatureEncoding] or [ErrBankSignatureInvalid]. On
// [ErrBankKeyIDMismatch] the bank may have rotated its key: fetch it again
// and retry, as [BankRequestHandler] does. monobank support (December
// 2026) said the key has changed once in all time, recently, so expect
// another change. Parse the body only after VerifyBankSignature returned
// nil.
// https://api.monobank.ua/docs/corporate.html
func VerifyBankSignature(key *bank.ServerKey, keyID string, body []byte, xSign string) error {
	if key == nil || key.PubKey == nil {
		return ErrBankPubKeyMissing
	}
	if keyID != key.ID {
		return fmt.Errorf("%w (%q)", ErrBankKeyIDMismatch, key.ID)
	}
	if xSign == "" {
		return ErrBankSignatureMissing
	}
	sig, err := base64.StdEncoding.DecodeString(xSign)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBankSignatureEncoding, err)
	}
	if len(sig) != rawSignatureLen {
		return fmt.Errorf("%w: %d bytes", ErrBankSignatureEncoding, len(sig))
	}
	r := new(big.Int).SetBytes(sig[:rawSignatureLen/2])
	s := new(big.Int).SetBytes(sig[rawSignatureLen/2:])
	digest := sha256.Sum256(body)
	// ecdsa.Verify refuses r or s outside [1, n).
	if !ecdsa.Verify(key.PubKey, digest[:], r, s) {
		return ErrBankSignatureInvalid
	}

	return nil
}

// BankKeyProvider returns the bank's current public key. [bank.Client]
// implements it; in tests, plug in a fake.
type BankKeyProvider interface {
	ServerKey(ctx context.Context) (*bank.ServerKey, error)
}

// statementItemType is the "type" of the webhook event the corporate
// spec describes, the only one [BankRequestOptions.Accounts] filters.
const statementItemType = "StatementItem"

// DefaultBankRequestMaxBodyBytes is the cap on the body of a bank request used
// when [BankRequestOptions.MaxBodyBytes] is not set.
const DefaultBankRequestMaxBodyBytes = 1 << 20

// defaultBankRequestEventTimeout is [BankRequestOptions.EventTimeout]
// when it is not set. The bank's first retry comes right away and waits
// for OnRequest; 30 s keeps OnRequest clear of the retry 60 s later.
const defaultBankRequestEventTimeout = 30 * time.Second

// BankRequestOptions configures [NewBankRequestHandler].
type BankRequestOptions struct {
	// Keys is required. The handler calls Keys.ServerKey on the first
	// request that needs the key (or in [BankRequestHandler.Warm]), and
	// again when a request's X-Key-Id differs from the cached key's id.
	// Calls are shared by concurrent requests, bounded by 3 s each and
	// started at most once per 5 s.
	Keys BankKeyProvider

	// OnRequest is required. It receives the body of a request whose
	// signature verified, as received and not parsed. An error makes
	// the handler answer 500, so the bank delivers it again; nil answers
	// 200.
	//
	// The handler is for webhook events: a body with "type" and "data".
	// A monoKEP callback (a body with "requestId" and "documents") goes
	// to [SignatureCallbackHandler]. The signature proves only that the
	// bank sent the body, so give the bank an address that cannot be
	// guessed, with a random segment in the path. To receive the events of some accounts
	// only, set Accounts; when an event should trigger something of its
	// own, check what that depends on.
	//
	// Deduplicate before acting. The spec gives a webhook event 5 s to
	// be answered with 200 and retries it right away, after 60 s and
	// after 600 s, and the same operation can arrive more than once
	// (retries, several active requests of a client): key an event on
	// statementItem.id. Use a persistent store (Redis, SQL): an in-memory
	// one loses its state on restart, and the body carries no freshness
	// token, so a validly signed body intercepted once can be sent again
	// after the restart and pass. Hand slow work off to a queue.
	//
	// Take the key atomically before acting, for example with SQL INSERT
	// … ON CONFLICT DO NOTHING or Redis SET NX, and act only if this
	// request took it; do not check first and record after. The bank's
	// first retry comes right away, after a 5 s timeout, and OnRequest is
	// not stopped when that request ends (see EventTimeout). Within this
	// handler, deliveries of an event with the same statementItem.id run
	// OnRequest one at a time: the retry waits for the first to return,
	// and if its own request ends first, it is answered 503 (and OnError
	// is called), so the bank delivers it again later. Other bodies, and
	// an event without statementItem.id, are not serialized. This does
	// not extend across processes: with several replicas, two of them can
	// run OnRequest for the same event at once.
	//
	// Nothing in the body is checked but the signature: an event can lack
	// its id, amount or currency, so look at them before taking it for a
	// payment.
	//
	// Its context does not end when the request does; see EventTimeout.
	OnRequest func(ctx context.Context, body []byte) error

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// reading starts; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// Accounts, when non-nil, limits the webhook events OnRequest gets to
	// those on these accounts and jars (the event's data.account). Nil,
	// the default, passes every event. An empty non-nil list, or an empty
	// id in it, makes NewBankRequestHandler fail with
	// [ErrInvalidAccounts]. NewBankRequestHandler copies the list.
	//
	// The spec says data.account is an id from client-info
	// ([Client.ClientInfo]: accounts[].id and jars[].id), but a shared
	// card and some jars send events under ids that client-info does not
	// list: add those ids explicitly. For example, a service that sends a
	// ticket to a charity event for each donation to a client's jar lists
	// that jar.
	//
	// The handler reads data.account after the signature is verified,
	// and only from a body with "type": "StatementItem", the event the
	// spec describes. Such an event on another account is answered 200
	// without OnRequest and passed to OnOtherAccount. One without a
	// data.account that can be read, other bodies, and event types the SDK
	// does not know reach OnRequest as without Accounts, so no event of
	// yours is lost.
	Accounts []string

	// OnOtherAccount is optional. It receives the bodies of events that
	// Accounts leaves out, verified and not parsed, before the handler
	// answers 200, on the request's context; keep it quick. Without
	// Accounts it is never called.
	OnOtherAccount func(ctx context.Context, body []byte)

	// EventTimeout bounds OnRequest. 0 or a negative value means 30 s.
	//
	// OnRequest's context keeps the request's values but does not end
	// when the request does: the bank stops waiting after 5 s, and a slow
	// database write in OnRequest still finishes. The bank retries a
	// failed event right away, after 60 s and after 600 s, so the first
	// retry can arrive while OnRequest still runs for the same event; it
	// then waits (see OnRequest). Keep EventTimeout below 60 s, so the
	// second retry finds the first OnRequest finished. The timeout only
	// ends the context: an OnRequest that ignores ctx runs on.
	//
	// The handler answers after OnRequest returns. http.Server.Shutdown
	// waits for it, so give Shutdown's context more than EventTimeout to
	// let requests finish; a server WriteTimeout or the bank hanging up
	// only means the answer does not arrive. A retry still waiting for
	// the first delivery waits on its own request and gets 503 when that
	// ends.
	EventTimeout time.Duration

	// OnError is optional. It receives every rejected request (with
	// one of the errors of [VerifyBankSignature], a key-fetch error or
	// *http.MaxBytesError), a retry that stopped waiting for the first
	// delivery (with its request's context error) and errors from
	// OnRequest. The errors never include the body.
	OnError func(err error)

	// MaxBodyBytes caps the request body; 0 or less means
	// [DefaultBankRequestMaxBodyBytes]. A larger body is answered 413.
	MaxBodyBytes int64
}

// Handler configuration errors.
var (
	// ErrNilBankKeyProvider indicates that BankRequestOptions.Keys is not set.
	ErrNilBankKeyProvider = errors.New("corporate: BankRequestOptions.Keys is required")
	// ErrNilOnRequest indicates that BankRequestOptions.OnRequest is not
	// set.
	ErrNilOnRequest = errors.New("corporate: BankRequestOptions.OnRequest is required")
	// ErrInvalidAccounts indicates that BankRequestOptions.Accounts is an
	// empty non-nil list or contains an empty id.
	ErrInvalidAccounts = errors.New("corporate: BankRequestOptions.Accounts: want nil or a list of non-empty ids")
)

// BankRequestHandler is an http.Handler for the webhook events the bank
// signs and sends to your corporate webhook (X-Key-Id and X-Sign).
//
// It is not meant for monoKEP callbacks ([SignatureCreateRequest.CallbackURL]).
// The spec (v261113) does not mention a signature; monobank staff said in
// the developer chat on 2026-12-14 that the callback carries no X-Key-Id
// or X-Sign, and this handler answers a request without X-Sign with 401.
// Serve the callback with [SignatureCallbackHandler] on a path of its own.
//
// For a POST it reads the body, checks it with [VerifyBankSignature]
// and passes it to [BankRequestOptions.OnRequest]:
//
//   - no X-Sign or X-Key-Id, or a bad signature → 401;
//   - the key cannot be loaded → 503;
//   - X-Key-Id differs from the cached key and the key cannot be
//     fetched again yet → 503, so the bank retries later;
//   - body over the limit → 413;
//   - body not read within [BankRequestOptions.BodyTimeout] → 408, another
//     read error → 400;
//   - an event on an account outside [BankRequestOptions.Accounts] →
//     200 without OnRequest;
//   - a retry of an event whose request ends while it waits for the
//     first delivery's OnRequest → 503 without OnRequest;
//   - OnRequest returned an error → 500; otherwise 200.
//
// Nothing but [BankRequestOptions.OnError] is called or queued for before
// the signature is verified. After three failed attempts the bank gives the
// event up; the spec says the corporate webhook is not switched off, so read
// what was missed from the statement.
//
// A POST with an empty body gets 200 without a signature check and
// without OnRequest: the spec says the bank sends such a request when
// the webhook is set, and does not say it is signed. Other methods get
// 405.
//
// [NewBankRequestHandler] does no network I/O; call
// [BankRequestHandler.Warm] at startup so the first delivery does not
// wait for the key.
type BankRequestHandler struct {
	opts    BankRequestOptions
	maxBody int64
	// accounts is the set from BankRequestOptions.Accounts; nil passes
	// every event.
	accounts map[string]struct{}
	keys     keycache.Cache[bank.ServerKey]
	// inflight serializes deliveries of an event with the same
	// statementItem.id, so a retry does not run OnRequest alongside the
	// first delivery.
	inflight keylock.Map
}

// NewBankRequestHandler validates opts and returns a handler.
//
//	bc := bank.New()
//	h, err := corporate.NewBankRequestHandler(corporate.BankRequestOptions{
//		Keys: bc,
//		OnRequest: func(ctx context.Context, body []byte) error {
//			return queue.Put(ctx, body)
//		},
//	})
//	if err != nil {
//		return err
//	}
//	if err := h.Warm(ctx); err != nil {
//		return err
//	}
//	http.Handle("/mono/corp/webhook", h)
func NewBankRequestHandler(opts BankRequestOptions) (*BankRequestHandler, error) {
	if opts.Keys == nil {
		return nil, ErrNilBankKeyProvider
	}
	if opts.OnRequest == nil {
		return nil, ErrNilOnRequest
	}
	accounts, err := accountSet(opts.Accounts)
	if err != nil {
		return nil, err
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultBankRequestMaxBodyBytes
	}

	return &BankRequestHandler{opts: opts, maxBody: maxBody, accounts: accounts}, nil
}

// accountSet builds the set of BankRequestOptions.Accounts. A nil list
// means every account; an empty one would drop every event, which is
// never meant.
func accountSet(ids []string) (map[string]struct{}, error) {
	if ids == nil {
		return nil, nil
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: the list is empty", ErrInvalidAccounts)
	}
	set := make(map[string]struct{}, len(ids))
	for i, id := range ids {
		if id == "" {
			return nil, fmt.Errorf("%w: id %d is empty", ErrInvalidAccounts, i)
		}
		set[id] = struct{}{}
	}

	return set, nil
}

// parseEvent reads data.account and data.statementItem.id of a
// StatementItem event; ok is false for any other body. Only that type is
// filtered and serialized: a body of another shape, one that is not
// JSON, or an event type added later, which may have no data.account,
// is the caller's to judge, as without Accounts.
func parseEvent(body []byte) (account, id string, ok bool) {
	var ev struct {
		Type string `json:"type"`
		Data struct {
			Account       string          `json:"account"`
			StatementItem json.RawMessage `json:"statementItem"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &ev) != nil || ev.Type != statementItemType {
		return "", "", false
	}
	// Read on its own, so an item of an unexpected shape still leaves the
	// account to filter by; such an event is only not serialized.
	var item struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(ev.Data.StatementItem, &item) == nil {
		id = item.ID
	}

	return ev.Data.Account, id, true
}

// otherAccount reports whether account is outside h.accounts.
func (h *BankRequestHandler) otherAccount(account string) bool {
	if h.accounts == nil {
		return false
	}
	_, ok := h.accounts[account]

	return !ok
}

// Warm loads the bank key if it is not loaded yet and returns the
// fetch error, if any. Its fetch is bounded by ctx's deadline, or by
// 10 s when ctx has none.
func (h *BankRequestHandler) Warm(ctx context.Context) error {
	if h.opts.Keys == nil {
		return ErrNilBankKeyProvider
	}
	if err := h.keys.Warm(ctx, h.opts.Keys.ServerKey); err != nil {
		return fmt.Errorf("corporate: fetch ServerKey: %w", err)
	}

	return nil
}

// KeyID returns the id of the cached bank key, or "" before it is
// loaded.
func (h *BankRequestHandler) KeyID() string {
	if k := h.keys.Get(); k != nil {
		return k.ID
	}

	return ""
}

// ServeHTTP implements http.Handler.
func (h *BankRequestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}
	// Taken first, so a key fetched from here on counts as fetched
	// after this request arrived.
	mark := h.keys.Mark()
	if h.opts.Keys == nil || h.opts.OnRequest == nil {
		h.reportError(errors.New("corporate: BankRequestHandler not initialized, use NewBankRequestHandler"))
		http.Error(w, "not ready", http.StatusServiceUnavailable)

		return
	}

	body, ok := h.readBody(w, r)
	if !ok {
		return
	}
	if len(body) == 0 {
		// The test request sent when the webhook is set. Nothing in it
		// is trusted or delivered.
		w.WriteHeader(http.StatusOK)

		return
	}
	if status, err := h.verify(r, mark, body); err != nil {
		h.reportError(err)
		http.Error(w, http.StatusText(status), status)

		return
	}

	account, id, isEvent := parseEvent(body)
	if isEvent && account != "" && h.otherAccount(account) {
		if h.opts.OnOtherAccount != nil {
			h.opts.OnOtherAccount(r.Context(), body)
		}
		w.WriteHeader(http.StatusOK)

		return
	}

	h.deliver(w, r, id, body)
}

// deliver runs OnRequest for a verified body. Deliveries of an event
// with the same statementItem.id (id is "" for any other body) run one
// at a time within this handler: a retry that arrives while OnRequest
// still runs for the first waits on its own request's context and gets
// 503 when that ends, so the bank delivers it again.
func (h *BankRequestHandler) deliver(w http.ResponseWriter, r *http.Request, id string, body []byte) {
	if id != "" {
		unlock, err := h.inflight.Lock(r.Context(), id)
		if err != nil {
			h.reportError(fmt.Errorf("corporate: wait for a concurrent delivery of the same event: %w", err))
			http.Error(w, "concurrent delivery in progress", http.StatusServiceUnavailable)

			return
		}
		// Deferred so a panicking OnRequest still releases the id.
		defer unlock()
	}

	timeout := h.opts.EventTimeout
	if timeout <= 0 {
		timeout = defaultBankRequestEventTimeout
	}
	// Not cancelled with the request: the bank hanging up after 5 s must
	// not stop OnRequest halfway through a write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
	defer cancel()
	if err := h.opts.OnRequest(ctx, body); err != nil {
		h.reportError(fmt.Errorf("corporate: OnRequest: %w", err))
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}
	w.WriteHeader(http.StatusOK)
}

// readBody reads the body within the size limit. On failure it answers
// the request and returns false.
func (h *BankRequestHandler) readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := bodyread.Read(w, r, h.maxBody, h.opts.BodyTimeout)
	if err == nil {
		return body, true
	}
	h.reportError(fmt.Errorf("corporate: rejected bank request: read body: %w", err))
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
	} else {
		http.Error(w, "read body", bodyread.Status(err))
	}

	return nil, false
}

// verify checks the signature of body with the bank key, fetching the
// key again when X-Key-Id names another one. On failure it returns the
// status to answer with and the error to report.
func (h *BankRequestHandler) verify(r *http.Request, mark uint64, body []byte) (int, error) {
	// An unsigned request can never verify; refuse it before it can
	// cause a key fetch.
	sign, keyID := r.Header.Get("X-Sign"), r.Header.Get("X-Key-Id")
	if sign == "" {
		return http.StatusUnauthorized, fmt.Errorf("corporate: rejected bank request: %w", ErrBankSignatureMissing)
	}
	if keyID == "" {
		return http.StatusUnauthorized, fmt.Errorf("corporate: rejected bank request: %w: X-Key-Id is missing", ErrBankKeyIDMismatch)
	}

	key, err := h.keys.Load(r.Context(), h.opts.Keys.ServerKey)
	if err != nil {
		return http.StatusServiceUnavailable, fmt.Errorf("corporate: load ServerKey: %w", err)
	}
	var rerr error
	if keyID != key.ID {
		// The bank may have rotated its key. A key fetched after mark,
		// including one loaded just above, is not fetched again.
		rerr = h.keys.Refresh(r.Context(), mark, h.opts.Keys.ServerKey)
		if rerr != nil && !errors.Is(rerr, keycache.ErrThrottled) {
			h.reportError(fmt.Errorf("corporate: refresh ServerKey on X-Key-Id mismatch: %w", rerr))
		}
		if k := h.keys.Get(); k != nil {
			key = k
		}
	}

	verr := VerifyBankSignature(key, keyID, body, sign)
	switch {
	case verr == nil:
		return http.StatusOK, nil
	case rerr != nil && keyID != key.ID:
		// Not checked against a key fetched after the request arrived;
		// the bank retries in 60 s, when one can be.
		return http.StatusServiceUnavailable,
			fmt.Errorf("corporate: rejected bank request: %w: not rechecked with a newer key: %w", verr, rerr)
	default:
		return http.StatusUnauthorized, fmt.Errorf("corporate: rejected bank request: %w", verr)
	}
}

func (h *BankRequestHandler) reportError(err error) {
	if h.opts.OnError != nil {
		h.opts.OnError(err)
	}
}
