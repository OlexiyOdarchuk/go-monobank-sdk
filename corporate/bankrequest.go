package corporate

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/apphook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/dedupclaim"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/inprogress"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keyfetch"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/memdedup"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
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
	sig, err := decodeBankSignature(xSign)
	if err != nil {
		return err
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

// decodeBankSignature decodes X-Sign, which must be base64 of 64 bytes.
func decodeBankSignature(xSign string) ([]byte, error) {
	sig, err := base64.StdEncoding.DecodeString(xSign)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBankSignatureEncoding, err)
	}
	if len(sig) != rawSignatureLen {
		return nil, fmt.Errorf("%w: %d bytes", ErrBankSignatureEncoding, len(sig))
	}

	return sig, nil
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

// dedupRecordTimeout bounds the deduper's Add, Complete and Release after
// OnRequest, which run detached from the request.
const dedupRecordTimeout = dedupclaim.Timeout

// unrecordedCapacity bounds the in-memory set of keys whose OnRequest
// succeeded but which the store failed to record.
const unrecordedCapacity = 1024

// repeatWindow is how long a repeat of an event can come: the spec names
// retries after 60 and 600 s.
const repeatWindow = 11 * time.Minute

// BankRequestOptions configures [NewBankRequestHandler].
//
// [BankRequestOptions.LogValue] and [BankRequestOptions.Format] show how many
// accounts there are, not their ids.
type BankRequestOptions struct {
	// Keys is required. The handler calls Keys.ServerKey on the first
	// request that needs the key (or in [BankRequestHandler.Warm]), and
	// again when a request's X-Key-Id differs from the cached key's id.
	// Concurrent requests share a call. The next one may start 30 s after a
	// successful call and 5 s after a failed one. A request waits for it at
	// most 3 s and is then answered 503; the call goes on, for up to 45 s,
	// and its key serves the next delivery. These calls do not wait for a
	// slot of the client's rate limiter (monobank.WithRateLimiter) and do not
	// take one; a direct call of the client does.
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
	// guessed, with a random segment in the path. To receive the events of
	// some accounts only, set Accounts; when an event should trigger
	// something of its own, check what that depends on.
	//
	// The spec gives a webhook event 5 s to be answered with 200 and retries
	// it right away, after 60 s and after 600 s; hand slow work off to a
	// queue. The same operation can also arrive more than once for other
	// reasons (several active requests of a client). The handler recognises
	// a repeat by statementItem.id and answers it 200 without OnRequest, by
	// default from the memory of this process; see Dedup for a store that
	// survives a restart. The body carries no freshness token, so without
	// one a validly signed body can pass again after a restart.
	//
	// Within this handler, deliveries of one event run OnRequest one at a
	// time: a retry waits for the first to return. 3 s after it arrived, or
	// when its own request ends, it is answered 503 (and OnError is called),
	// so the bank delivers it again later. This does not extend across
	// processes: with several replicas, two of them can run OnRequest for the
	// same event at once unless DedupClaim is set.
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
	// it gets the request; a deadline set by middleware is replaced. Set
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
	// OnRequest's context keeps the request's values but does not end when the
	// request does: the bank stops waiting after 5 s, and a slow database
	// write in OnRequest still finishes. The bank retries a failed event right
	// away, after 60 s and after 600 s, so the first retry can arrive while
	// OnRequest still runs for the same event; it then waits (see OnRequest).
	// Keep EventTimeout below 60 s, so the second retry finds the first
	// OnRequest finished; with DedupClaim or DedupToken under 56 s, as the
	// lease of a claim has to fit under those 60 s too. The timeout only ends
	// the context: an OnRequest that ignores ctx runs on.
	//
	// The time before OnRequest is not part of it: up to 3 s after the
	// request arrived for the wait for the bank's key and for the first
	// delivery of the same event, then 2 s for the deduper's check (Has or
	// Claim). When one of them takes longer, the answer is 503. The
	// deduper's record gets 2 s after OnRequest.
	//
	// The handler answers after OnRequest returns. When the program stops,
	// call http.Server.Shutdown and then
	// [BankRequestHandler.WaitForHandlers], with a context that lasts 10 s
	// longer than EventTimeout, to let requests finish; a server
	// WriteTimeout or the bank hanging up only means the answer does not
	// arrive.
	EventTimeout time.Duration

	// Dedup is optional. The handler consults it before OnRequest and answers
	// a repeat 200 without running OnRequest: the spec says that the same
	// operation can arrive more than once and tells to filter repeats out by
	// statementItem.id. The key is "bank-request|" and that id; for a body
	// without an id that can be read, "bank-request|sha256:" and the hex
	// SHA-256 of the body. The types are those of package webhook, see
	// [webhook.Deduper], and because of the prefix one store can serve a
	// [webhook.Handler] too: each handler handles an event once. An event of
	// another type without "data" has no key and always runs OnRequest. Set
	// at most one of Dedup, DedupContext, DedupClaim and DedupToken.
	//
	// With none of them the handler uses its own [webhook.NewMemoryDeduper]
	// with the default capacity. That memory belongs to this handler in this
	// process: it is empty after a restart, and other processes do not see
	// it. For production set a store that lasts. NoDedup turns it off.
	//
	// Deliveries with the same key run one at a time within this handler; the
	// second then finds the first recorded. Two processes can still run
	// OnRequest for one event at once; DedupClaim prevents that.
	Dedup webhook.Deduper

	// DedupContext is the alternative to Dedup for stores whose calls take a
	// context and can fail (Redis, SQL). When Has fails, the answer is 503
	// without OnRequest, and the bank delivers the event again. When Add
	// fails after OnRequest succeeded, the answer is still 200, the error
	// goes to OnError, and this handler remembers the key in memory (the last
	// 1024 such keys); other processes, and this one after a restart, only
	// see the store. Has and Add each run on a context that the request
	// ending does not cancel, bounded by 2 s: a Has that takes longer has
	// failed.
	//
	// A store that is down for longer than the bank's three attempts, about
	// 11 minutes, costs the events of that time: read them from the
	// statement. The spec says the corporate webhook is not switched off.
	DedupContext webhook.ContextDeduper

	// DedupClaim is the alternative to Dedup and DedupContext for several
	// replicas that share one store: checking and recording a key is one
	// atomic Claim (see [webhook.ClaimDeduper]; the lease has to be longer
	// than EventTimeout plus 4 s, 34 s with the default). ClaimDone → 200 and
	// ClaimBusy → 503, both without OnRequest; a Claim error, also when its
	// 2 s run out → 503; an unknown state → 500. After ClaimAcquired an error
	// or a panic of OnRequest releases the key and a success completes it. A
	// failed Complete is handled as a failed Add of DedupContext; a failed
	// Release is reported to OnError, and the key is busy until its lease
	// ends.
	DedupClaim webhook.ClaimDeduper

	// DedupToken is DedupClaim for a store that can tell one claim of a key
	// from another: Complete and Release get the token that Claim returned, so
	// a claim that expired and now belongs to another replica stays as it is
	// (see [webhook.TokenDeduper]). The answers are those of DedupClaim. Set
	// at most one of the four.
	DedupToken webhook.TokenDeduper

	// NoDedup turns deduplication off, for an application whose OnRequest
	// recognises repeats itself. Deliveries with the same key still run one
	// at a time. Setting it together with a deduper is an error
	// ([ErrDedupConflict]).
	NoDedup bool

	// OnError is optional. It receives every rejected request (with one of the
	// errors of [VerifyBankSignature], a key-fetch error or
	// *http.MaxBytesError), a retry that stopped waiting for the first
	// delivery (3 s after it arrived, or with its request's context error) and
	// errors from OnRequest and from the deduper. The errors never include the
	// body or a header's value.
	//
	// It also hears when a function of the application panics; the panic then
	// goes on to net/http, which gives no answer, so the delivery counts as
	// failed. A panic of OnError itself is swallowed and changes no answer.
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
	// ErrDedupConflict indicates that more than one of
	// BankRequestOptions.Dedup, DedupContext, DedupClaim, DedupToken and
	// NoDedup is set.
	ErrDedupConflict = errors.New("corporate: BankRequestOptions: set at most one of Dedup, DedupContext, DedupClaim, DedupToken and NoDedup")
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
// For a POST it checks the form of the headers, reads the body, checks it
// with [VerifyBankSignature] and passes it to [BankRequestOptions.OnRequest]:
//
//   - no X-Sign or X-Key-Id, or an X-Sign that is not base64 of 64 bytes →
//     401 before the body is read, which closes the connection;
//   - a bad signature → 401;
//   - the key cannot be loaded → 503;
//   - X-Key-Id differs from the cached key and the key cannot be
//     fetched again yet → 503, so the bank retries later;
//   - body over the limit → 413, at once when Content-Length says so;
//   - body that did not arrive whole within
//     [BankRequestOptions.BodyTimeout] → 408;
//   - an event on an account outside [BankRequestOptions.Accounts] →
//     200 without OnRequest;
//   - an event already processed → 200 without OnRequest. The handler
//     deduplicates by default, in the memory of this process
//     ([BankRequestOptions.Dedup]; [BankRequestOptions.NoDedup] turns it
//     off);
//   - an event held by another replica ([webhook.ClaimBusy]), or a deduper
//     that cannot be asked → 503 without OnRequest;
//   - a retry of an event that still waits for the first delivery's OnRequest
//     3 s after it arrived, or whose request ended meanwhile → 503 without
//     OnRequest;
//   - OnRequest returned an error → 500; otherwise 200.
//
// Nothing but [BankRequestOptions.OnError] is called, asked or queued for
// before the signature is verified. After three failed attempts the bank
// gives the event up; the spec says the corporate webhook is not switched
// off, so read what was missed from the statement.
//
// A POST with an empty body gets 200 whatever its headers are and
// without OnRequest: the spec says the bank sends such a request when
// the webhook is set, and does not say it is signed. If the headers are
// missing or malformed, the handler waits for a body without a
// Content-Length, to tell an empty one from another: up to 1 s, or less under a
// shorter [BankRequestOptions.BodyTimeout] or server ReadTimeout. Behind a
// ResponseWriter without SetReadDeadline and Unwrap only the server's
// ReadTimeout limits this wait. Other methods get
// 405 with Allow.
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
	dedup    webhook.TokenDeduper // from the options or the default; nil with NoDedup
	// unrecorded holds keys whose OnRequest succeeded but which DedupContext
	// or DedupClaim failed to record, so this process does not run it for
	// them again. Nil otherwise.
	unrecorded *webhook.MemoryDeduper
	// inflight serializes deliveries with the same key, so a retry does not
	// run OnRequest alongside the first delivery, and the deduper's check,
	// OnRequest and the record run as a unit.
	inflight keylock.Map
	// running counts the verified deliveries, for WaitForHandlers.
	running inprogress.Counter
	// memory is the set of the deduper when that is a MemoryDeduper.
	memory *memdedup.Set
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
	set := 0
	for _, ok := range []bool{opts.Dedup != nil, opts.DedupContext != nil, opts.DedupClaim != nil, opts.DedupToken != nil, opts.NoDedup} {
		if ok {
			set++
		}
	}
	if set > 1 {
		return nil, ErrDedupConflict
	}
	accounts, err := accountSet(opts.Accounts)
	if err != nil {
		return nil, err
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultBankRequestMaxBodyBytes
	}

	h := &BankRequestHandler{opts: opts, maxBody: maxBody, accounts: accounts}
	switch {
	case opts.Dedup != nil:
		h.dedup = recordOnly{legacyDeduper{opts.Dedup}}
		h.memory = memdedup.WebhookSet(opts.Dedup)
	case opts.DedupContext != nil:
		h.dedup = recordOnly{opts.DedupContext}
		h.unrecorded = webhook.NewMemoryDeduper(unrecordedCapacity)
	case opts.DedupClaim != nil:
		h.dedup = untokened{opts.DedupClaim}
		h.unrecorded = webhook.NewMemoryDeduper(unrecordedCapacity)
	case opts.DedupToken != nil:
		h.dedup = opts.DedupToken
		h.memory = memdedup.WebhookSet(opts.DedupToken)
		h.unrecorded = webhook.NewMemoryDeduper(unrecordedCapacity)
	case !opts.NoDedup:
		own := webhook.NewMemoryDeduper(0)
		h.dedup = recordOnly{legacyDeduper{own}}
		h.memory = memdedup.WebhookSet(own)
	}
	if h.memory != nil {
		h.memory.Watch(repeatWindow)
	}

	return h, nil
}

// recordOnly adapts a webhook.ContextDeduper to webhook.TokenDeduper so the
// handler has a single code path, as in the webhook package: a key it has
// not recorded is always acquired, and there is nothing to release.
type recordOnly struct{ d webhook.ContextDeduper }

func (r recordOnly) Claim(ctx context.Context, key string) (webhook.ClaimState, string, error) {
	seen, err := r.d.Has(ctx, key)
	switch {
	case err != nil:
		return 0, "", err
	case seen:
		return webhook.ClaimDone, "", nil
	default:
		return webhook.ClaimAcquired, "", nil
	}
}

func (r recordOnly) Complete(ctx context.Context, key, _ string) error { return r.d.Add(ctx, key) }

func (recordOnly) Release(context.Context, string, string) error { return nil }

// untokened adapts a webhook.ClaimDeduper to webhook.TokenDeduper.
type untokened struct{ d webhook.ClaimDeduper }

func (u untokened) Claim(ctx context.Context, key string) (webhook.ClaimState, string, error) {
	state, err := u.d.Claim(ctx, key)

	return state, "", err
}

func (u untokened) Complete(ctx context.Context, key, _ string) error { return u.d.Complete(ctx, key) }

func (u untokened) Release(ctx context.Context, key, _ string) error { return u.d.Release(ctx, key) }

// legacyDeduper adapts a webhook.Deduper to webhook.ContextDeduper.
type legacyDeduper struct{ d webhook.Deduper }

func (l legacyDeduper) Has(_ context.Context, key string) (bool, error) { return l.d.Has(key), nil }

func (l legacyDeduper) Add(_ context.Context, key string) error {
	l.d.Add(key)

	return nil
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

// keyPrefix starts every key this handler gives to the deduper.
const keyPrefix = "bank-request|"

// parseEvent reads the account and the deduper's key of a verified body.
//
// account is data.account of a StatementItem event and "" for any other body
// or an account that cannot be read: a body of another shape, one that is
// not JSON, or an event type added later, which may have no data.account, is
// the caller's to judge, as without Accounts.
//
// key is statementItem.id of a StatementItem event, which the spec names for
// filtering repeats out. A repeat carries the same body, so any other body
// has its hash; an event of another type without "data" has "", because
// nothing in it tells one event from the next. keyPrefix keeps the keys apart
// from those of webhook.Handler in a store both use.
func parseEvent(body []byte) (account, key string) {
	var ev struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	err := json.Unmarshal(body, &ev)
	if err == nil && ev.Type != statementItemType && len(ev.Data) == 0 {
		return "", ""
	}
	sum := sha256.Sum256(body)
	key = keyPrefix + "sha256:" + hex.EncodeToString(sum[:])
	if err != nil || ev.Type != statementItemType {
		return "", key
	}
	var data struct {
		Account       string          `json:"account"`
		StatementItem json.RawMessage `json:"statementItem"`
	}
	if json.Unmarshal(ev.Data, &data) != nil {
		return "", key
	}
	// Read on its own, so an item of an unexpected shape still leaves the
	// account to filter by.
	var item struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data.StatementItem, &item) == nil && strings.TrimSpace(item.ID) != "" {
		key = keyPrefix + item.ID
	}

	return data.Account, key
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
// fetch error, if any. It waits until ctx's deadline, or 10 s when
// ctx has none; the fetch goes on after that, for up to 45 s.
func (h *BankRequestHandler) Warm(ctx context.Context) error {
	if h.opts.Keys == nil {
		return ErrNilBankKeyProvider
	}
	if err := h.keys.Warm(ctx, h.fetchKey); err != nil {
		return fmt.Errorf("corporate: fetch ServerKey: %w", err)
	}

	return nil
}

func (h *BankRequestHandler) fetchKey(ctx context.Context) (*bank.ServerKey, error) {
	return h.opts.Keys.ServerKey(keyfetch.With(ctx))
}

// KeyID returns the id of the cached bank key, or "" before it is
// loaded.
func (h *BankRequestHandler) KeyID() string {
	if k := h.keys.Get(); k != nil {
		return k.ID
	}

	return ""
}

// WaitForHandlers waits until the deliveries this handler is processing are
// finished or ctx ends. Call it when the program stops, after
// http.Server.Shutdown: over HTTP/2 Shutdown does not wait for a handler
// whose connection the bank has closed, and the program would end while
// OnRequest runs. Give both a context that lasts 10 s longer than
// EventTimeout.
//
// A delivery counts from the moment its signature is verified until
// OnRequest has returned, or panicked, and the result is recorded; one that
// waits for another counts too. WaitForHandlers stops nothing: a delivery
// that arrives meanwhile is processed and waited for as well. A report of
// undocumented API behaviour (see package undocumented) is not a delivery and
// is not waited for.
//
// If ctx ends first, the error wraps ctx.Err() and says how many deliveries
// are still being processed.
func (h *BankRequestHandler) WaitForHandlers(ctx context.Context) error {
	return h.running.Wait(ctx, "corporate")
}

// ServeHTTP implements http.Handler.
func (h *BankRequestHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reader := bodyread.Begin(w, r, h.opts.BodyTimeout)
	apphook.Serve(h.opts.OnError, "corporate", func() { h.serve(w, r, reader) })
}

func (h *BankRequestHandler) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		return
	}
	// Taken first, so a key fetched from here on counts as fetched
	// after this request arrived.
	mark := h.keys.Mark()
	// The start of the 3 s for every wait of this delivery.
	arrived := time.Now()
	if h.opts.Keys == nil || h.opts.OnRequest == nil {
		h.reportError(errors.New("corporate: BankRequestHandler not initialized, use NewBankRequestHandler"))
		http.Error(w, "not ready", http.StatusServiceUnavailable)

		return
	}

	// A request that no key can verify is refused for its headers, before
	// its body is read and a key is fetched.
	herr := checkBankHeaders(r.Header)
	if herr != nil && !reader.Empty() {
		h.reportError(fmt.Errorf("corporate: rejected bank request: %w", herr))
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)

		return
	}
	var body []byte
	if herr == nil {
		var ok bool
		if body, ok = h.readBody(w, reader); !ok {
			return
		}
	}
	if len(body) == 0 {
		// The test request sent when the webhook is set, whatever its
		// headers are. Nothing in it is trusted or delivered.
		w.WriteHeader(http.StatusOK)

		return
	}
	if status, err := h.verify(r, mark, arrived, body); err != nil {
		h.reportError(err)
		http.Error(w, http.StatusText(status), status)

		return
	}

	defer h.running.Begin()()
	account, key := parseEvent(body)
	if account != "" && h.otherAccount(account) {
		if h.opts.OnOtherAccount != nil {
			h.opts.OnOtherAccount(r.Context(), body)
		}
		w.WriteHeader(http.StatusOK)

		return
	}

	h.look(r, body).Serve(w, func(w http.ResponseWriter) { h.deliver(w, r, arrived, key, body) })
}

// deliver runs OnRequest for a verified body, consulting the deduper around
// it. Deliveries with the same key ("" for a body without one) run one at a
// time within this handler: a retry that arrives while OnRequest still runs
// for the first waits for it until 3 s after it arrived, or until its own
// request's context ends, and gets 503, so the bank delivers it again.
// Otherwise it finds the first recorded, or runs OnRequest if that failed.
//
// From the deduper's check on nothing ends with the request: the bank hanging
// up after 5 s must not stop OnRequest halfway through a write, nor leave the
// key claimed.
func (h *BankRequestHandler) deliver(w http.ResponseWriter, r *http.Request, arrived time.Time, key string, body []byte) {
	if key != "" {
		unlock, err := h.inflight.LockWithin(r.Context(), key, keylock.Left(arrived))
		if err != nil {
			h.reportError(fmt.Errorf("corporate: wait for a concurrent delivery of the same event: %w", err))
			http.Error(w, "concurrent delivery in progress", http.StatusServiceUnavailable)

			return
		}
		// Deferred so a panicking OnRequest still releases the key.
		defer unlock()
	}

	if h.dedup == nil || key == "" {
		if h.run(w, r, body) {
			w.WriteHeader(http.StatusOK)
		}

		return
	}
	if h.unrecorded != nil && h.unrecorded.Has(key) {
		// OnRequest already succeeded here; only the store missed it.
		w.WriteHeader(http.StatusOK)

		return
	}
	token, acquired := h.claim(r.Context(), w, key)
	if !acquired {
		return
	}
	completed := false
	// Deferred so a panicking OnRequest releases the claim too; registered
	// after unlock, so it runs first and a waiter here sees it released.
	defer func() {
		if completed {
			return
		}
		if err := h.record(r.Context(), h.dedup.Release, key, token); err != nil {
			h.reportError(fmt.Errorf("corporate: dedup release: %w", err))
		}
	}()
	if !h.run(w, r, body) {
		return
	}
	completed = true
	if err := h.record(r.Context(), h.dedup.Complete, key, token); err != nil {
		// OnRequest has run; an error answer would only bring the event
		// back. The key is kept before the report, in case OnError panics.
		if h.unrecorded != nil {
			h.unrecorded.Add(key)
		}
		h.reportError(fmt.Errorf("corporate: dedup record: %w", err))
	}
	h.reportForgotten()
	w.WriteHeader(http.StatusOK)
}

// run calls OnRequest, with all of EventTimeout. When it fails, run has
// answered the request.
func (h *BankRequestHandler) run(w http.ResponseWriter, r *http.Request, body []byte) bool {
	timeout := h.opts.EventTimeout
	if timeout <= 0 {
		timeout = defaultBankRequestEventTimeout
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
	defer cancel()
	err := h.opts.OnRequest(ctx, body)
	if err != nil {
		h.reportError(fmt.Errorf("corporate: OnRequest: %w", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
	}

	return err == nil
}

// claim claims key in the deduper. acquired is true when this delivery holds
// the key and runs OnRequest; otherwise it has answered the request.
func (h *BankRequestHandler) claim(ctx context.Context, w http.ResponseWriter, key string) (token string, acquired bool) {
	state, token, err := dedupclaim.Claim(ctx, h.dedup, key)
	if err != nil {
		// Fail closed: a retry later is better than a second run. 503,
		// because a store that cannot answer now is a temporary failure.
		h.reportError(fmt.Errorf("corporate: dedup check: %w", err))
		http.Error(w, "dedup check failed", http.StatusServiceUnavailable)

		return "", false
	}
	switch state {
	case webhook.ClaimAcquired:
		return token, true
	case webhook.ClaimDone:
		w.WriteHeader(http.StatusOK)
	case webhook.ClaimBusy:
		h.reportError(errors.New("corporate: delivery is being processed elsewhere"))
		http.Error(w, "delivery in progress", http.StatusServiceUnavailable)
	default:
		h.reportError(fmt.Errorf("corporate: dedup check: unknown claim state %d", state))
		http.Error(w, "dedup check failed", http.StatusInternalServerError)
	}

	return "", false
}

// record calls Complete or Release with a time limit of its own, not what is
// left of EventTimeout, so an OnRequest that used it up is still recorded.
func (*BankRequestHandler) record(ctx context.Context, call func(context.Context, string, string) error, key, token string,
) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dedupRecordTimeout)
	defer cancel()

	return call(ctx, key, token)
}

// readBody reads the body within the size limit. On failure it answers
// the request and returns false.
func (h *BankRequestHandler) readBody(w http.ResponseWriter, reader *bodyread.Body) ([]byte, bool) {
	body, err := reader.Read(h.maxBody)
	if err == nil {
		return body, true
	}
	h.reportError(fmt.Errorf("corporate: rejected bank request: %w", err))
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
	} else {
		// 408, and not 400: the body can arrive whole the next time.
		http.Error(w, "read body", http.StatusRequestTimeout)
	}

	return nil, false
}

// checkBankHeaders refuses headers that no key can verify: no X-Sign or
// X-Key-Id, or an X-Sign that is not a signature.
func checkBankHeaders(header http.Header) error {
	sign := header.Get("X-Sign")
	if sign == "" {
		return ErrBankSignatureMissing
	}
	if header.Get("X-Key-Id") == "" {
		return fmt.Errorf("%w: X-Key-Id is missing", ErrBankKeyIDMismatch)
	}
	_, err := decodeBankSignature(sign)

	return err
}

// verify checks the signature of body with the bank key, fetching the
// key again when X-Key-Id names another one. On failure it returns the
// status to answer with and the error to report.
func (h *BankRequestHandler) verify(r *http.Request, mark uint64, arrived time.Time, body []byte) (int, error) {
	sign, keyID := r.Header.Get("X-Sign"), r.Header.Get("X-Key-Id")
	key, err := h.keys.Load(r.Context(), arrived, h.fetchKey)
	if err != nil {
		return http.StatusServiceUnavailable, fmt.Errorf("corporate: load ServerKey: %w", err)
	}
	var rerr error
	if keyID != key.ID {
		// The bank may have rotated its key. A key fetched after mark,
		// including one loaded just above, is not fetched again.
		rerr = h.keys.Refresh(r.Context(), mark, arrived, h.fetchKey)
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
	apphook.Report(h.opts.OnError, err)
}

// reportForgotten tells OnError when the MemoryDeduper forgot a key that a
// repeat may still need.
func (h *BankRequestHandler) reportForgotten() {
	if h.memory != nil && h.memory.ForgotTooEarly() {
		h.reportError(errors.New("corporate: the in-memory deduper is full and forgot a key used less than 11 minutes ago, " +
			"so a repeat of that event would run again: raise the capacity of NewMemoryDeduper or use a store"))
	}
}
