package webhook

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relayseal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// DefaultMaxBodyBytes is the cap on webhook body size used when
// [Options.MaxBodyBytes] is not set. Real Mono payloads are tens of
// KB; 1 MiB leaves headroom and guards against OOM when an attacker
// posts a gigabyte body to your webhook URL.
const DefaultMaxBodyBytes = 1 << 20

// dedupAddTimeout bounds [ContextDeduper.Add], [ClaimDeduper.Complete]
// and [ClaimDeduper.Release] after OnEvent. They run detached from the
// request, so a client that hangs up right after OnEvent does not
// cancel the record; the bound keeps a stuck store from holding the
// request indefinitely.
const dedupAddTimeout = dedupclaim.Timeout

// defaultEventTimeout is [Options.EventTimeout] when it is not set. It
// is below the 60 s after which Mono delivers a failed event again, so
// the redelivery finds the first attempt finished.
const defaultEventTimeout = 30 * time.Second

// unrecordedCapacity bounds the in-memory set of keys of events that
// were handled (OnEvent or OnUnparsed succeeded, or OnUnparsed is not
// set) but whose DedupContext.Add, DedupClaim.Complete or DedupToken.Complete
// failed. This process does not try to record such a key again while it is in
// the set: a repeat is answered from memory, without asking the store. A full
// set forgets the least recently used key.
const unrecordedCapacity = 1024

// repeatWindow is how long a repeat of a delivery can come: the spec
// names retries after 60 and 600 s.
const repeatWindow = 11 * time.Minute

// KeyProvider is anything that knows how to return the bank's current
// public key. [bank.Client] implements it; in tests, plug in a fake.
type KeyProvider interface {
	ServerKey(ctx context.Context) (*bank.ServerKey, error)
}

// Options configures [NewHandler].
//
// [Options.LogValue] and [Options.Format] show how many
// accounts there are, not their ids.
type Options struct {
	// Keys is required. The handler calls Keys.ServerKey on the first
	// POST that needs the key (or in [Handler.Warm]) to load the
	// current bank public key, and again whenever an incoming X-Key-Id
	// stops matching the cached one (i.e. Mono rotated the key).
	// monobank support (December 2026) said the signing key has changed
	// once in all time, recently; expect another change and keep
	// checking.
	//
	// Fetches are coalesced (one call for a burst of concurrent requests) and
	// throttled: the next refresh may start 30 s after a successful call and
	// 5 s after a failed one. A request waits for a call until 3 s after it
	// arrived, or until its own context ends, and is then answered 503; the
	// call goes on, for up to 45 s, and its key serves the next delivery.
	// These calls do not wait for a slot of the client's rate limiter
	// (monobank.WithRateLimiter) and do not take one, their retries included;
	// a direct call of the client does.
	Keys KeyProvider

	// OnEvent is required. It receives the verified and parsed
	// payload. If it returns a non-nil error, the handler responds
	// 500 and Mono retries delivery; nil → 200 (ack).
	//
	// A valid signature says that the event comes from monobank. Mount
	// the handler on an address that cannot be guessed, and when an
	// event triggers something of its own (a ticket to a charity event
	// for a donation), check what that depends on. See "Receiving
	// events" in the package documentation.
	//
	// A repeated delivery does not reach it, see Dedup.
	//
	// OnEvent runs synchronously inside the HTTP request, and the spec
	// gives the whole response 5 s ("Якщо сервіс користувача не
	// відповість протягом 5с…"). Hand slow work off to a queue. Its
	// context does not end when the request does; see EventTimeout.
	OnEvent func(ctx context.Context, event *Response) error

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// it gets the request; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// Accounts, when non-nil, limits OnEvent to events on these accounts
	// and jars (the event's data.account). Nil, the default, delivers
	// every event. An empty non-nil list, or an empty id in it, makes
	// NewHandler fail with [ErrInvalidAccounts]. NewHandler copies the
	// list.
	//
	// Take the ids from client-info (personal.Client.ClientInfo:
	// accounts[].id and jars[].id), but a shared card and auxiliary jars
	// send events under ids that client-info does not list: add those ids
	// explicitly. For example, a program that sends a ticket to a
	// charity event for each donation to one jar lists only that jar.
	//
	// An event on another account is answered 200, never an error code
	// (three failed deliveries switch the webhook off) unless relaying it
	// fails, as for any event, without the deduper and without OnEvent,
	// and is passed to OnOtherAccount. The check runs after the signature
	// and before the deduper. An event of an unknown type is not filtered:
	// see OnUnknownType.
	//
	// A signed event for OnUnparsed is filtered too when its account can be
	// read from the body as the relay reads it (a single "type"
	// "StatementItem" and a non-empty string data.account, keys spelled
	// exactly): one on another account is answered 200 without the
	// deduper and without OnUnparsed, relayed by the relay's own rule, and
	// reported to OnError ([ErrUnparsedOtherAccount]). Like any event of
	// another account it is not recorded by the deduper, so a later
	// configuration that lists the account still processes a redelivery.
	// An event whose account cannot be read (missing, not a string, empty,
	// invalid UTF-8) goes to OnUnparsed, so no event of your own is lost.
	//
	// Accounts does not limit what [Options.Relay] passes on: the relay
	// applies its own account rule.
	Accounts []string

	// OnOtherAccount is optional. It receives the events that Accounts
	// leaves out, before the handler answers 200, on the request's context;
	// keep it quick. Without Accounts it is never called. An event for
	// OnUnparsed that Accounts leaves out does not reach it, as there is no
	// whole [Response] to give: it is reported to OnError
	// ([ErrUnparsedOtherAccount]).
	OnOtherAccount func(ctx context.Context, event *Response)

	// EventTimeout bounds OnEvent. 0 or a negative value means 30 s.
	//
	// OnEvent's context keeps the request's values but does not end when the
	// request does: Mono hangs up after 5 s, and a slow database write in
	// OnEvent still finishes and is recorded by the deduper, so the redelivery
	// 60 s later is acknowledged without running OnEvent again. Keep
	// EventTimeout below those 60 s. With DedupClaim or DedupToken the lease
	// of a claim has to fit under them too ([ClaimDeduper]), so keep
	// EventTimeout under 56 s, and under 52 s with Relay. The timeout only
	// ends the context: an OnEvent that ignores ctx runs on.
	//
	// The time before OnEvent is not part of it: up to 3 s after the
	// delivery arrived for the wait for the bank's key and for a concurrent
	// duplicate (see Dedup), then the calls of your stores: the deduper's
	// check (Has or Claim) and, with Relay, the calls of its record store.
	// Each has at most 2 s, and together they may last until 4 s after the
	// delivery arrived or take 2 s, whichever ends later. When a wait or a
	// check takes longer, the answer is 503. The check of the relay's record has
	// at least 0.5 s, and recording an event that the relay has queued 1 s. So
	// the checks are over within the bank's 5 s, or 5.5 s when that of the
	// relay needs its 0.5 s, and OnEvent starts at most 1 s after them. The
	// deduper's record gets 2 s of its own after OnEvent.
	//
	// OnUnknownType can start later, because it runs also when the deduper
	// fails. If a Claim takes its 2 s and returns a token with its error, the
	// Release of that token has 2 s more. The checks are then over within
	// 7.5 s of the arrival, and OnUnknownType starts within 8.5 s.
	//
	// The handler answers after OnEvent returns. When the program stops,
	// call http.Server.Shutdown and then [Handler.WaitForHandlers], with a
	// context that lasts 15 s longer than EventTimeout, to let
	// deliveries finish, and give a container a grace period longer
	// than that. The defaults are too short: Docker gives 10 s (docker stop
	// --timeout, stop_grace_period), Kubernetes 30 s
	// (terminationGracePeriodSeconds). A server WriteTimeout or the bank
	// hanging up only means the answer does not arrive.
	EventTimeout time.Duration

	// OnUnknownEvent is optional. It receives the raw body of a signed
	// event whose "type" is not one of the Type* constants, or that has
	// none: the event is authentic, the SDK just does not know it yet. A nil
	// error → 200; an error → 500, and Mono delivers the event again, as
	// with OnEvent.
	//
	// It runs as OnEvent does: on the context of EventTimeout, after the age
	// check, the deduper and the relay. The deduper's key is "sha256:" and
	// the hex SHA-256 of the body; a body without "data" has nothing that
	// tells one event from another, so it is not deduplicated. Accounts does
	// not apply to it. A body with a key that its object has twice goes to
	// OnUnparsed.
	//
	// When neither OnUnknownEvent nor OnUnknownType is set, such an event is
	// answered 200 without asking the deduper, because three failed
	// deliveries switch the webhook off, and OnError receives an error
	// wrapping [ErrUnknownType].
	OnUnknownEvent func(ctx context.Context, raw []byte) error

	// OnUnknownType is the older form of OnUnknownEvent: it cannot return an
	// error, so an event it could not handle is answered 200 all the same
	// and does not come again. The deduper does not change that either: when
	// it fails, or says that another replica holds the event, OnError hears
	// of it and the function runs. Setting both is an error
	// ([ErrUnknownTypeConflict]).
	OnUnknownType func(ctx context.Context, raw []byte)

	// OnPayment is optional. It receives the final state of a payment made
	// with personal.Client.CreatePayment. The spec (v261218) says that the
	// bank sends it to the token's webhook when the payment was created
	// without a callbackUrl. The body is the one of /personal/payment/status
	// and not an event: it has no "type". The handler recognises it by a
	// "paymentId" and no "type".
	//
	// It is not known whether that request is signed: the spec does not say.
	// The handler gives OnPayment only a body whose X-Sign verified, like
	// every other body; an unsigned one is answered 401, and three failed
	// deliveries can switch the webhook off. A payment with a callbackUrl of
	// its own avoids that. Compare PaymentID with the ones you stored and
	// read the state with personal.Client.PaymentStatus before acting on it.
	//
	// A nil error → 200; an error → 500, and Mono delivers the body again. It
	// runs as OnEvent does; the deduper's key is "sha256:" and the hex
	// SHA-256 of the body. The body has no time that MaxEventAge checks. One
	// without a paymentId, status, amount or ccy that can be read, or with a
	// key that its object has twice, goes to OnUnparsed. When OnPayment is not
	// set, the body goes where an event of an unknown type goes.
	OnPayment func(ctx context.Context, payment *personal.PaymentStatus) error

	// OnUnparsed is optional. It receives a signed event that [Parse]
	// refuses (a value of another JSON type than the SDK expects, such as
	// a fractional amount, a body that is not JSON, or an object at any depth
	// that has a key twice), and a statement
	// event without its statementItem.id, time, amount or currencyCode, or,
	// when Accounts is set, without data.account: OnEvent would get it with
	// empty fields.
	//
	// It gets the raw body and the reason, with a ready report for the SDK's
	// issue tracker (see [Unparsed]). A nil error → 200; an error → 500, and
	// Mono delivers the event again, as with OnEvent.
	//
	// When OnUnparsed is not set, such an event is answered 200 and
	// OnError receives an error wrapping [ErrUnparsed] whose text is
	// [Unparsed.Message]: the reason and a link to report it. Either way
	// the event is not lost to a 400, which would bring it back and,
	// after three attempts, switch the webhook off. Set at least one of
	// OnUnparsed and OnError: without both such an event leaves no trace.
	//
	// It runs as OnEvent does: on the context of EventTimeout, after the
	// age check, the deduper and the relay. The deduper's key is
	// "sha256:" and the hex SHA-256 of the body, as such a body has no
	// transaction id that can be read. With Accounts, an event whose
	// account can be read and is not listed does not reach OnUnparsed (see
	// Accounts); one whose account cannot be read does. An event whose
	// "type" is a string other than StatementItem goes where unknown types
	// go, whatever the shape of its data, unless a key in it is repeated.
	// The age and the account of an event are not known when a key on the way
	// to them is repeated, in any letter case: it is then not dropped for them.
	// A repeated key brings the final state of a payment here too, also when
	// OnPayment is not set.
	OnUnparsed func(ctx context.Context, u *Unparsed) error

	// OnError is optional. It is invoked for failures the handler
	// cannot surface through the HTTP response (for example, a
	// key-fetch failure), for every rejected POST: missing or
	// invalid X-Sign (wrapping [ErrBadSignature] or
	// [ErrBadSignatureEncoding]) and an oversized body
	// (*http.MaxBytesError), for a signed event the SDK cannot read when
	// OnUnparsed is not set ([ErrUnparsed]), for one of an unknown type when
	// no function takes it ([ErrUnknownType]), and for one whose account
	// Accounts leaves out ([ErrUnparsedOtherAccount]). The errors never
	// include the body or a value from it. Use for logging / metrics.
	//
	// It also hears when a function of the application panics; the panic then
	// goes on to net/http, which gives no answer, so the delivery counts as
	// failed. A panic of OnError itself is swallowed and changes no answer.
	OnError func(err error)

	// Relay is optional: relay.New in the webhook/relay package, which
	// forwards events to other programs. When set, the handler passes
	// every verified new event to it before OnEvent or any other
	// function of yours; see [Relay] for when it is called and how its
	// errors are answered. Accounts does not limit what is relayed: the
	// relay applies its own account rule. While the relay is stopping
	// every POST is answered 503. Setting Relay turns the age check on:
	// see MaxEventAge.
	Relay Relay

	// MaxEventAge, when above 0, makes the handler ignore events older
	// than this by the time they carry (statementItem.time): answered
	// 200, reported to OnError as [ErrEventTooOld], and given to neither
	// the deduper, Relay nor the caller's functions. It keeps someone who
	// captured a signed event from replaying it after the deduper forgot
	// it. 0 or a negative value means no check, or [DefaultMaxEventAge]
	// (24 h) when Relay is set. Keep the deduper's keys at least this
	// long. An event that carries no time is not checked.
	//
	// The bank's own redeliveries come within about 11 minutes, so a
	// handler behind a relay (which could replay what it forwards) can
	// set this too.
	MaxEventAge time.Duration

	// Dedup is optional. The handler consults it before OnEvent and
	// skips duplicates (responding 200 so Mono stops retrying): Mono
	// delivers an event again when it did not get the 200 in time, even
	// if OnEvent processed it. Set at most one of Dedup, DedupContext,
	// DedupClaim and DedupToken.
	//
	// With none of them the handler uses its own [NewMemoryDeduper] with
	// the default capacity of 100 000 ids. That memory belongs to this
	// handler in this process: it is empty after a restart, and other
	// processes do not see it. NoDedup turns it off.
	//
	// For production always use a PERSISTENT deduper (Redis/SQL) —
	// the in-memory default loses state on restart and
	// allows a replay attack: an attacker that intercepted a
	// validly signed webhook once can re-send it after your
	// restart, because Mono does not include a freshness token in
	// the payload.
	//
	// Concurrent deliveries of the same transaction id are serialized
	// within this Handler: the second waits for the first to finish,
	// then checks Has again, so OnEvent runs once. 3 s after the second
	// arrived, or when its request's context ends, it is answered 503 (and
	// OnError is called), so Mono delivers it again later. This does
	// not extend across processes: with several
	// replicas behind a load balancer, two of them can still receive
	// the same event at once and both run OnEvent. Make OnEvent
	// idempotent, or use DedupClaim, if that matters.
	Dedup Deduper

	// DedupContext is the alternative to Dedup for stores whose calls
	// take a context and can fail (Redis, SQL). Setting both is an
	// error ([ErrDedupConflict]). It is serialized per transaction id
	// in the same way as Dedup.
	//
	// When Has fails, the handler responds 503 without running OnEvent
	// and reports the error to OnError: Mono retries later, which is
	// preferable to risking a second run of a payment event. The status
	// is 503 and not 500 because the failure is temporary: nothing is
	// wrong with the event, only the store cannot answer now. When Add
	// fails after OnEvent succeeded, the handler still responds 200
	// and reports the error. Has and Add each run on a context that the
	// request ending does not cancel, bounded by 2 s: a Has that takes
	// longer has failed. With Relay, Has and the calls of the relay's Record
	// also have a limit together, see EventTimeout.
	//
	// After a failed Add the handler remembers the key in memory (the
	// last 1024 such keys), so later deliveries of it to this handler,
	// including one already waiting for the first, are acknowledged
	// without running OnEvent. Other processes, and this one after a
	// restart, only see the store and may run OnEvent for it again.
	//
	// The cost of failing closed: Mono retries a personal webhook
	// after 60 s and 600 s and then disables it, so a store outage of
	// roughly 11 minutes or more can switch the webhook off; it then
	// has to be set again (personal.Client.SetWebHook).
	DedupContext ContextDeduper

	// DedupClaim is the alternative to Dedup and DedupContext for
	// several replicas that share one store: checking and recording an
	// id is one atomic Claim, so two replicas that receive the same
	// delivery at once do not both run OnEvent (see [ClaimDeduper]).
	// Setting more than one of the three is an error
	// ([ErrDedupConflict]). Within this handler deliveries are
	// serialized per id as with Dedup.
	//
	// ClaimDone → 200 without OnEvent. ClaimBusy → 503 without OnEvent,
	// so Mono delivers the event again 60 s later, by when the holder
	// has completed or released it or its lease has run out; like any
	// non-200 answer this counts toward the webhook being disabled. A
	// Claim error → 503 without OnEvent, as a failed Has of DedupContext,
	// also when Claim's 2 s run out;
	// an unknown state, a mistake in the ClaimDeduper that waiting does
	// not mend → 500 without OnEvent. After
	// ClaimAcquired, an OnEvent error releases the id and answers 500; a
	// panic releases the id and then propagates as a panic of the handler
	// (net/http aborts the response: the connection on HTTP/1.x, the
	// stream on HTTP/2); a success completes it and answers 200. A failed
	// Complete is reported to OnError, still answered 200, and
	// remembered in memory as for DedupContext; until the lease runs out
	// other replicas see the id as busy. A failed Release is reported to
	// OnError; the id is then busy until its lease runs out.
	DedupClaim ClaimDeduper

	// DedupToken is DedupClaim for a store that can tell one claim of an id
	// from another: Complete and Release get the token that Claim returned, so
	// a claim that expired and now belongs to another replica stays as it is
	// (see [TokenDeduper]). The answers are those of DedupClaim. Set at most
	// one of the four.
	DedupToken TokenDeduper

	// NoDedup turns deduplication off, for an application whose OnEvent
	// recognises repeats itself: every delivery that verifies runs
	// OnEvent, and none is remembered. Setting it together with a deduper
	// is an error ([ErrDedupConflict]).
	NoDedup bool

	// MaxBodyBytes is the upper bound on the webhook request body.
	// 0 or a negative value falls back to [DefaultMaxBodyBytes]
	// (1 MiB). Real Mono payloads are tens of KB, so the default
	// limit is safe. When exceeded, the handler responds with 413
	// Request Entity Too Large, if its X-Sign has the form of a signature;
	// otherwise with 401. A Relay with an HTTP API must be able to
	// keep an event this large: [NewHandler] refuses one whose
	// relay.APIOptions.MaxPullBytes (64 MiB unless set) is less.
	MaxBodyBytes int64
}

// Handler is a ready http.Handler that accepts signed Mono webhooks.
// Behavior:
//
//   - GET /your-path returns 200. The published personal spec says Mono
//     pings the URL with a GET on subscription to verify it, requiring
//     "строго HTTP статус-кодом 200". monobank support (December 2026)
//     said no test request is sent when the personal address is set; the
//     handler still answers a GET, and a HEAD, with 200, which is
//     harmless. Other methods get 405 with Allow. Neither needs the bank
//     key.
//   - A POST with an empty body (zero bytes) gets 200 before the
//     signature is checked, and does not reach the deduper, the relay, any
//     function of the caller or OnError. The corporate spec (v261113)
//     describes a webhook address check as a "test POST without a body"
//     with a 5 s timeout, and corporate.BankRequestHandler answers it the
//     same way, so one address works behind either handler. The personal
//     spec describes a GET instead, and monobank support (December 2026)
//     says no test request is sent when the personal address is set. An
//     empty body is not an event the bank signed, so nothing is trusted or
//     acted on. A body of one space, or "{}", is not empty and is checked
//     like any other.
//   - POST checks the form of X-Sign first, then reads the body: a missing
//     X-Sign, or one that is not base64, or neither 64 bytes nor DER, → 401,
//     whatever the body is. An answer given before the body is read closes
//     the connection. For a body without a Content-Length it
//     waits first, to tell an empty POST from another one: up to 1 s, or
//     less under a shorter [Options.BodyTimeout] or server ReadTimeout.
//     Behind a ResponseWriter without SetReadDeadline and Unwrap only the
//     server's ReadTimeout limits this wait.
//   - Then it loads the bank key if it is not cached yet, verifies X-Sign (calling
//     [KeyProvider.ServerKey] again if X-Key-Id changed), parses the
//     payload and runs OnEvent. Bad signature → 401;
//     503 for a bad signature under a changed X-Key-Id when the key
//     cannot be refetched yet (below); key unavailable → 503;
//     body too large → 413, at once when Content-Length says so; a body
//     that did not arrive whole or in time → 408; an account outside
//     [Options.Accounts] → 200 without OnEvent or OnUnparsed; OnEvent returned
//     an error → 500; otherwise 200. A signed body [Parse] refuses, or one
//     without an id, a time, an amount or a currency, goes to
//     [Options.OnUnparsed] in place of OnEvent: 200, or 500 when it returns an
//     error.
//   - The final state of a payment goes to [Options.OnPayment], with the
//     same answers, and an event of a type the SDK does not know to
//     [Options.OnUnknownEvent].
//   - Nothing but [Options.OnError] is called, asked or queued for before
//     the signature is verified.
//   - An event already processed → 200 without OnEvent or OnUnparsed. The
//     relay passes it on only if it did not before because of
//     X-Mono-Relay-Hops. The handler deduplicates by default, in the memory of
//     this process ([Options.Dedup]; [Options.NoDedup] turns it off). A
//     deduper that cannot be asked, or an event held by another replica
//     ([ClaimBusy]) → 503.
//   - With [Options.Relay]: while the relay is stopping, every POST →
//     503; an event older than [Options.MaxEventAge] → 200 and nothing
//     else; the relay could not take the event → 500 (503 when it
//     started stopping meanwhile, when its Record store could not be
//     asked, or when a concurrent delivery of the same event was still
//     being relayed 3 s after this one arrived). A body the bank signed
//     that Parse refuses is relayed too.
//
// The key is loaded lazily: [NewHandler] does no network I/O, and the first
// POST that needs the key fetches it (one fetch for concurrent first requests,
// each waiting until 3 s after it arrived, retried no sooner than 5 s after a
// failure). Calling [Handler.Warm] at startup is recommended: it fails early
// when the bank is unreachable, and it keeps the key fetch out of the first
// delivery's 5 s.
//
// When X-Key-Id differs from the cached key's id and the signature does
// not verify, the answer is 401 only after the key was fetched after the
// request arrived; the request that loads the key lazily gets 401
// straight away. Otherwise the handler refetches the key, at most once
// per 30 s. Within 30 s after a key was fetched, including [Handler.Warm] and
// a lazy load by an earlier request, and while the key provider fails,
// it cannot, and the answer is 503: Mono delivers the event again after
// 60 s, when a newer key can be fetched. So right after Warm, a request
// with a new X-Key-Id and a wrong signature gets 503, not 401.
//
// Any answer other than 200 within 5 s counts as a failed delivery.
// Per the spec Mono retries after 60 and 600 s, and if the third
// attempt also fails "функція буде вимкнута": the webhook is switched
// off. Bank support confirmed it (2026-12-30): after three failed
// deliveries the webhook has to be registered again
// (personal.Client.SetWebHook) to receive later transactions. So every
// non-200 status above, including a 401 for a signature the handler
// cannot verify, moves the subscription toward being disabled.
//
// Mounts on any router: net/http, chi, gin via http.HandlerFunc — it
// is a regular http.Handler. The zero value answers POST with 503;
// build handlers with [NewHandler].
type Handler struct {
	opts         Options
	maxBodyBytes int64
	dedup        TokenDeduper // from the options or the default; nil with NoDedup
	// unrecorded holds keys of events that were handled (OnEvent or
	// OnUnparsed succeeded, or OnUnparsed is not set) but whose
	// DedupContext.Add, DedupClaim.Complete or DedupToken.Complete failed, so
	// this process does not handle them again. Nil with Dedup, the default
	// deduper and NoDedup, which cannot fail.
	unrecorded *MemoryDeduper
	// accounts is the set from Options.Accounts; nil delivers every event.
	accounts     map[string]struct{}
	eventTimeout time.Duration
	// maxEventAge is the age check; 0 is none.
	maxEventAge time.Duration

	keys keycache.Cache[bank.ServerKey]
	// inflight serializes deliveries that share a transaction id, so
	// the Dedup check, OnEvent and the Dedup record run as a unit.
	inflight keylock.Map
	// running counts the verified deliveries, for WaitForHandlers.
	running inprogress.Counter
	// memory is the set of the deduper when that is a MemoryDeduper.
	memory *memdedup.Set
}

// Handler configuration errors.
var (
	// ErrNilKeyProvider indicates that Options.Keys is not set.
	ErrNilKeyProvider = errors.New("webhook.Options.Keys is required")
	// ErrNilOnEvent indicates that Options.OnEvent is not set.
	ErrNilOnEvent = errors.New("webhook.Options.OnEvent is required")
	// ErrDedupConflict indicates that more than one of Options.Dedup,
	// Options.DedupContext, Options.DedupClaim, Options.DedupToken and
	// Options.NoDedup is set.
	ErrDedupConflict = errors.New("webhook.Options: set at most one of Dedup, DedupContext, DedupClaim, DedupToken and NoDedup")
	// ErrUnknownTypeConflict indicates that both Options.OnUnknownEvent and
	// Options.OnUnknownType are set.
	ErrUnknownTypeConflict = errors.New("webhook.Options: set at most one of OnUnknownEvent and OnUnknownType")
	// ErrInvalidAccounts indicates that Options.Accounts is an empty
	// non-nil list or contains an empty id.
	ErrInvalidAccounts = errors.New("webhook.Options.Accounts: want nil or a list of non-empty ids")
)

// NewHandler validates opts and returns a Handler. It does no network
// I/O: the bank key is fetched on the first POST that needs it. ctx is
// not used and is kept for source compatibility.
//
// Calling [Handler.Warm] right after is recommended: it fails at
// startup when the key cannot be fetched, and it keeps the fetch out of
// the 5 s Mono gives the first delivery:
//
//	h, err := webhook.NewHandler(ctx, opts)
//	if err != nil {
//	    return err
//	}
//	if err := h.Warm(ctx); err != nil {
//	    return err
//	}
func NewHandler(_ context.Context, opts Options) (*Handler, error) {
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
	if opts.OnUnknownEvent != nil && opts.OnUnknownType != nil {
		return nil, ErrUnknownTypeConflict
	}
	accounts, err := accountSet(opts.Accounts)
	if err != nil {
		return nil, err
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	if c, ok := opts.Relay.(relayseal.BodyChecker); ok {
		if err := c.CheckMaxBody(relayseal.Seal{}, maxBody); err != nil {
			return nil, fmt.Errorf("webhook.Options.Relay: %w", err)
		}
	}
	h := &Handler{
		opts:         opts,
		maxBodyBytes: maxBody,
		accounts:     accounts,
		eventTimeout: opts.EventTimeout,
		maxEventAge:  maxEventAge(&opts),
	}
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

// accountSet builds the set of Options.Accounts. A nil list means every
// account; an empty one would drop every event, which is never meant.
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

// eventContext returns the context for OnEvent:
// it keeps the request's values, but not its cancellation, so the bank
// hanging up does not stop an event halfway through.
func (h *Handler) eventContext(r *http.Request) (context.Context, context.CancelFunc) {
	d := h.eventTimeout
	if d <= 0 {
		d = defaultEventTimeout
	}

	return context.WithTimeout(context.WithoutCancel(r.Context()), d)
}

// Warm loads the bank key if it is not loaded yet and returns the
// fetch error, if any. It is a no-op once a key is cached. Unlike the
// request path, Warm is not held back by the 5 s pause after a failed
// fetch: it is an explicit call and always tries. Warm usually runs
// at startup, outside any webhook's 5 s budget, so it waits
// until ctx's deadline, or 10 s when ctx has none. The fetch goes on after
// that, for up to 45 s, and still loads the key. A webhook request that
// arrives meanwhile shares the fetch but waits for it no longer than 3 s.
func (h *Handler) Warm(ctx context.Context) error {
	if h.opts.Keys == nil {
		return ErrNilKeyProvider
	}
	if err := h.keys.Warm(ctx, h.fetchKey); err != nil {
		return fmt.Errorf("webhook: fetch ServerKey: %w", err)
	}

	return nil
}

// KeyID returns the cached server-key identifier, or "" before the
// key is loaded. Handy for diagnostics/metrics (to see how often the
// key rotates; monobank support said in December 2026 that it has
// changed once so far).
func (h *Handler) KeyID() string {
	if k := h.keys.Get(); k != nil {
		return k.ID
	}

	return ""
}

func (h *Handler) fetchKey(ctx context.Context) (*bank.ServerKey, error) {
	return h.opts.Keys.ServerKey(keyfetch.With(ctx))
}

// WaitForHandlers waits until the deliveries this handler is processing are
// finished or ctx ends. Call it when the program stops, after
// http.Server.Shutdown: over HTTP/2 Shutdown does not wait for a handler
// whose connection the bank has closed, and the program would end while
// OnEvent runs. With a relay, call its
// Shutdown before both. Give both a context that lasts 15 s longer than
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
func (h *Handler) WaitForHandlers(ctx context.Context) error {
	return h.running.Wait(ctx, "webhook")
}

// ServeHTTP implements http.Handler — the full webhook-ingest logic:
// GET confirmation, POST with verification + parsing + dedup +
// OnEvent.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reader := bodyread.Begin(w, r, h.opts.BodyTimeout)
	apphook.Serve(h.opts.OnError, "webhook", func() { h.serve(w, r, reader) })
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		// Mono pings the URL with GET to verify the subscription.
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodPost:
		// fall through
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Taken before anything else, so a key fetched from here on counts
	// as fetched after this request arrived.
	mark := h.keys.Mark()
	arrived := time.Now()

	if h.opts.Relay != nil && h.opts.Relay.Stopping() {
		// The process is stopping: the bank delivers the event again,
		// to the next instance, after 60 s.
		h.reportError(fmt.Errorf("webhook: rejected delivery: %w", ErrShuttingDown))
		http.Error(w, "shutting down", http.StatusServiceUnavailable)

		return
	}

	if h.opts.Keys == nil {
		// A Handler{} built without NewHandler has nothing to verify
		// with.
		h.reportError(errors.New("webhook: Handler not initialized, use NewHandler"))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)

		return
	}

	// A request without a signature, or with one that no key can verify, is
	// refused for its header, before its body is read and a key is fetched.
	sign := r.Header.Get("X-Sign")
	if serr := checkSign(sign); serr != nil {
		if reader.Empty() {
			answerEmpty(w)

			return
		}
		h.reportError(fmt.Errorf("webhook: rejected delivery: %w", serr))
		text := "bad signature"
		if sign == "" {
			text = "missing signature"
		}
		http.Error(w, text, http.StatusUnauthorized)

		return
	}

	body, err := reader.Read(h.maxBodyBytes)
	if err != nil {
		h.reportError(fmt.Errorf("webhook: rejected delivery: %w", err))
		// MaxBytesReader returns *http.MaxBytesError on overflow.
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		// 408, and not 400: the body can arrive whole the next time.
		http.Error(w, "read body", http.StatusRequestTimeout)
		return
	}

	if len(body) == 0 {
		answerEmpty(w)

		return
	}

	key, err := h.keys.Load(r.Context(), arrived, h.fetchKey)
	if err != nil {
		h.reportError(fmt.Errorf("load ServerKey: %w", err))
		http.Error(w, "key not ready", http.StatusServiceUnavailable)

		return
	}
	incomingKeyID := r.Header.Get("X-Key-Id")
	var rerr error
	if incomingKeyID != "" && incomingKeyID != key.ID {
		// A key fetched after mark, including one loaded just above,
		// is not fetched again.
		rerr = h.keys.Refresh(r.Context(), mark, arrived, h.fetchKey)
		if rerr != nil && !errors.Is(rerr, keycache.ErrThrottled) {
			h.reportError(fmt.Errorf("refresh ServerKey on X-Key-Id mismatch: %w", rerr))
		}
		// Another request may have fetched a newer key meanwhile, even
		// when this refresh could not run.
		if k := h.keys.Get(); k != nil {
			key = k
		}
	}

	if verr := Verify(key.PubKey, body, sign); verr != nil {
		if errors.Is(verr, ErrBadSignature) && rerr != nil && incomingKeyID != key.ID {
			h.reportError(fmt.Errorf("webhook: rejected delivery: %w: not rechecked with a newer key: %w", verr, rerr))
			http.Error(w, "key not confirmed, retry later", http.StatusServiceUnavailable)

			return
		}
		h.reportError(fmt.Errorf("webhook: rejected delivery: %w", verr))
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	defer h.running.Begin()()
	h.handle(w, r, h.read(body), body, arrived)
}

// checkSign refuses an X-Sign that is missing or that no key can verify.
func checkSign(sign string) error {
	if sign == "" {
		return errors.New("missing X-Sign")
	}
	_, err := decodeSignature(sign)

	return err
}

// answerEmpty answers a POST without a body, whatever its headers are. It is
// the bank's documented check of the address: the corporate spec describes a
// POST without a body (its test request), and the personal spec describes a
// GET. monobank support (December 2026) said no test request is sent when the
// personal address is set; the handler still answers both with 200, which is
// harmless. A body of zero bytes is no signed event, so nothing in it is
// trusted or handed on, and no key is fetched for it. It comes after the
// shutdown check, so a stopping process still sends the bank to the next
// instance.
func answerEmpty(w http.ResponseWriter) { w.WriteHeader(http.StatusOK) }

// delivery is what a verified body turned out to be.
type delivery struct {
	// event is the body as Parse reads it, also when the handler finds it
	// incomplete. The relay gets it for a body with a repeated key too, with
	// the last value, so that what it selects does not depend on that check.
	// nil for a body Parse refuses for another reason and for the other kinds.
	event *Response
	// unparsed is set for a body no typed function may get: Parse refused
	// it, or it lacks a field that tells one payment from another.
	unparsed *Unparsed
	// repeated is set for an unparsed body that has a key twice.
	repeated bool
	// payment is the final state of a payment, when OnPayment is set.
	payment *personal.PaymentStatus
}

// read says what a verified body is. The zero delivery is an event of a type
// the SDK does not know.
func (h *Handler) read(body []byte) delivery {
	event, err := decode(body)
	if reason := repeatedKey(body); reason != "" {
		d := delivery{unparsed: &Unparsed{Body: body, Reason: reason}, repeated: true}
		if err == nil {
			d.event = event
		}

		return d
	}
	switch {
	case err == nil:
		if reason := missingField(body, h.accounts != nil); reason != "" {
			return delivery{event: event, unparsed: &Unparsed{Body: body, Reason: reason}}
		}

		return delivery{event: event}
	case h.opts.OnPayment != nil && isPayment(body):
		payment, reason := readPayment(body)
		if reason != "" {
			return delivery{unparsed: &Unparsed{Body: body, Reason: reason}}
		}

		return delivery{payment: payment}
	// A type the SDK does not know may carry data of any shape, which Parse
	// refuses before it looks at the type.
	case errors.Is(err, ErrUnknownType) || otherType(body):
		return delivery{}
	default:
		return delivery{unparsed: newUnparsed(body)}
	}
}

// handle answers a verified delivery.
func (h *Handler) handle(w http.ResponseWriter, r *http.Request, d delivery, body []byte, arrived time.Time) {
	switch {
	case !(d.repeated && repeatedTime(body)) && h.tooOld(d.event, body):
		// 200: an error answer would only make the bank deliver it
		// again, and a replay is not the bank's.
		h.reportError(fmt.Errorf("webhook: ignored delivery: %w", ErrEventTooOld))
		w.WriteHeader(http.StatusOK)
	case d.unparsed != nil && !(d.repeated && repeatedAccount(body)) && h.otherAccountUnparsed(body):
		// As for a whole event of another account: relayed by the relay's
		// own rule, without the deduper, so it is not recorded as handled.
		if !h.relay(w, r, d.event, body, arrived, false) {
			return
		}
		h.reportError(fmt.Errorf("%w: %s", ErrUnparsedOtherAccount, d.unparsed.Reason))
		w.WriteHeader(http.StatusOK)
	case d.unparsed != nil:
		// The bank signed it: an error answer would only bring it back
		// and, after three, switch the webhook off. The relay selects by
		// the body, not by what Parse makes of it, so the targets whose
		// filter does not test the broken key still get it. Its account is
		// in Accounts, cannot be read, or Accounts is not set.
		seen := h.delivered(r, body).Unparsed()
		if d.repeated && otherType(body) {
			// Data of another shape is no fault in an event of an unknown
			// type, and a report has no words for a repeated key.
			seen = nil
		}
		seen.Serve(w, func(w http.ResponseWriter) {
			h.process(w, r, unparsedKey(body), "OnUnparsed", func(ctx context.Context) error {
				if h.opts.OnUnparsed == nil {
					h.reportError(d.unparsed.err())

					return nil
				}

				return h.opts.OnUnparsed(ctx, d.unparsed)
			}, d.event, body, arrived)
		})
	case d.payment != nil:
		h.delivered(r, body).Values(*d.payment).Serve(w, func(w http.ResponseWriter) {
			h.process(w, r, unparsedKey(body), "OnPayment", func(ctx context.Context) error {
				return h.opts.OnPayment(ctx, d.payment)
			}, nil, body, arrived)
		})
	case d.event == nil:
		// Without data nothing in the body tells one event from the next,
		// and a repeat cannot be told from a new one. Without a function
		// there is nothing a repeat could run twice.
		id := ""
		if h.opts.OnUnknownEvent != nil || h.opts.OnUnknownType != nil {
			if hasKey(body, "data") || isPayment(body) {
				id = unparsedKey(body)
			}
		}
		dedup := h.dedup
		if dedup != nil && h.opts.OnUnknownEvent == nil {
			dedup = &optionalClaim{TokenDeduper: dedup, report: h.reportError}
		}
		h.delivered(r, body).UnknownType(typeOf(body), undoc.Answered200ToOnUnknownType).Serve(w, func(w http.ResponseWriter) {
			h.processWith(dedup, w, r, id, "OnUnknownEvent", func(ctx context.Context) error {
				return h.unknown(ctx, body)
			}, nil, body, arrived)
		})
	case h.otherAccount(d.event):
		// Accounts limits what OnEvent gets, not what the relay passes
		// on: that has its own rule.
		if !h.relay(w, r, d.event, body, arrived, false) {
			return
		}
		if h.opts.OnOtherAccount != nil {
			h.opts.OnOtherAccount(r.Context(), d.event)
		}
		w.WriteHeader(http.StatusOK)
	default:
		h.delivered(r, body).Values(*d.event).Serve(w, func(w http.ResponseWriter) {
			h.deliver(w, r, d.event, body, arrived)
		})
	}
}

// unknown gives an event of an unknown type to the function that takes it,
// or reports that there is none.
func (h *Handler) unknown(ctx context.Context, body []byte) error {
	switch {
	case h.opts.OnUnknownEvent != nil:
		return h.opts.OnUnknownEvent(ctx, body)
	case h.opts.OnUnknownType != nil:
		h.opts.OnUnknownType(ctx, body)
	case isPayment(body):
		h.reportError(fmt.Errorf("webhook: the final state of a payment was not handled, OnPayment is not set: %w", ErrUnknownType))
	default:
		h.reportError(fmt.Errorf("webhook: an event was not handled, OnUnknownEvent is not set: %w", ErrUnknownType))
	}

	return nil
}

// otherAccount reports whether Options.Accounts leaves event out.
func (h *Handler) otherAccount(event *Response) bool {
	if h.accounts == nil {
		return false
	}
	_, mine := h.accounts[event.Data.AccountID]

	return !mine
}

// otherAccountUnparsed reports whether a body for OnUnparsed has a
// readable data.account that Options.Accounts leaves out. An account that
// cannot be read gives false, so the application's own events are never
// dropped.
func (h *Handler) otherAccountUnparsed(body []byte) bool {
	if h.accounts == nil {
		return false
	}
	account, ok := unparsedAccount(body)
	if !ok {
		return false
	}
	_, mine := h.accounts[account]

	return !mine
}

// deliver runs OnEvent for a verified event, consulting the deduper
// around it. Unless NoDedup is set, deliveries that share a transaction
// id are serialized within this process: a duplicate that arrives while
// the first is still in OnEvent waits, then sees the id recorded and
// acks without running OnEvent. If the first one's OnEvent failed, the
// duplicate runs it; if only recording the id failed, the duplicate
// still acks without running it (see unrecorded).
//
// Waiting for the id ends 3 s after the delivery arrived, or with the
// request's context, so a delivery the bank gave up on stops waiting. From the
// deduper's check on nothing ends with the request: once a delivery holds the
// id, the bank hanging up cannot leave it claimed but neither completed nor
// released.
func (h *Handler) deliver(w http.ResponseWriter, r *http.Request, event *Response, body []byte, arrived time.Time) {
	h.process(w, r, event.Data.Transaction.ID, "OnEvent", func(ctx context.Context) error {
		return h.opts.OnEvent(ctx, event)
	}, event, body, arrived)
}

// process runs the caller's function run (named name in errors) for a
// verified delivery whose deduper key is id ("" for none), as deliver
// describes: the deduper, the relay, then run.
func (h *Handler) process(w http.ResponseWriter, r *http.Request, id, name string,
	run func(ctx context.Context) error, event *Response, body []byte, arrived time.Time,
) {
	h.processWith(h.dedup, w, r, id, name, run, event, body, arrived)
}

// processWith is process with a deduper of the caller's choice.
func (h *Handler) processWith(dedup TokenDeduper, w http.ResponseWriter, r *http.Request, id, name string,
	run func(ctx context.Context) error, event *Response, body []byte, arrived time.Time,
) {
	if id == "" {
		dedup = nil
	}
	if dedup == nil {
		if !h.relay(w, r, event, body, arrived, false) {
			return
		}
		ctx, cancel := h.eventContext(r)
		defer cancel()
		if err := run(ctx); err != nil {
			h.reportError(fmt.Errorf("%s: %w", name, err))
			// Non-200 → Mono retries (after 60 s and 600 s, then
			// disables the webhook).
			http.Error(w, "callback failed", http.StatusInternalServerError)

			return
		}
		w.WriteHeader(http.StatusOK)

		return
	}

	unlock, err := h.inflight.LockWithin(r.Context(), id, keylock.Left(arrived))
	if err != nil {
		h.reportError(fmt.Errorf("wait for a concurrent delivery of the same event: %w", err))
		http.Error(w, "concurrent delivery in progress", http.StatusServiceUnavailable)

		return
	}
	// Deferred so a panicking OnEvent still releases the id.
	defer unlock()
	if h.unrecorded != nil && h.unrecorded.Has(id) {
		// The event was already handled here; only the store missed it.
		h.repeated(w, r, event, body, arrived)

		return
	}
	// The claim and the relay's calls of its Record share a time limit. The
	// function and the calls after it get r, which does not have it.
	limited := r.WithContext(dedupclaim.Share(r.Context(), arrived))
	token, state := h.claim(limited.Context(), w, dedup, id)
	switch state {
	case ClaimAcquired:
	case ClaimDone:
		h.repeated(w, limited, event, body, arrived)

		return
	default:
		return
	}

	completed := false
	// Deferred so a panicking OnEvent releases the claim too; registered
	// after unlock, so it runs first and a waiter here sees it released.
	defer func() {
		if !completed {
			h.releaseClaim(r.Context(), dedup, id, token)
		}
	}()
	// After the claim, so a delivery already processed is not passed on;
	// a failure releases the claim (above), so the bank's redelivery is
	// processed.
	if !h.relay(w, limited, event, body, arrived, false) {
		return
	}
	// Made here, so the function has all of EventTimeout.
	ctx, cancel := h.eventContext(r)
	defer cancel()
	if err = run(ctx); err != nil {
		h.reportError(fmt.Errorf("%s: %w", name, err))
		// Non-200 → Mono retries (after 60 s and 600 s, then disables
		// the webhook). The id is released, not recorded, so the retry
		// runs OnEvent again.
		http.Error(w, "callback failed", http.StatusInternalServerError)

		return
	}
	completed = true
	// OnEvent has run; failing the response now would only make Mono
	// deliver the event again. Complete gets its own bound, not what is
	// left of EventTimeout, so an OnEvent that used it up is recorded.
	rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), dedupAddTimeout)
	err = dedup.Complete(rctx, id, token)
	rcancel()
	if err != nil {
		// The id is kept before the report, in case OnError panics.
		if h.unrecorded != nil {
			h.unrecorded.Add(id)
		}
		h.reportError(fmt.Errorf("webhook: dedup record: %w", err))
	}
	h.reportForgotten()
	w.WriteHeader(http.StatusOK)
}

// repeated answers a delivery whose event was processed before. The relay
// is told of it: an event it did not pass on because of the counter is passed
// on, once, when it comes again with a smaller one.
func (h *Handler) repeated(w http.ResponseWriter, r *http.Request, event *Response, body []byte, arrived time.Time) {
	if h.relay(w, r, event, body, arrived, true) {
		w.WriteHeader(http.StatusOK)
	}
}

// claim claims id in dedup. With ClaimAcquired the caller now holds the id
// and runs OnEvent, and ClaimDone is for the caller to answer; after another
// state claim has answered the request.
func (h *Handler) claim(ctx context.Context, w http.ResponseWriter, dedup TokenDeduper, id string,
) (token string, state ClaimState) {
	state, token, err := dedupclaim.Claim(ctx, dedup, id)
	if err != nil {
		// Fail closed: a retry from Mono later is better than a second run of a
		// payment event. 503, because a store that cannot answer now is a
		// temporary failure.
		h.reportError(fmt.Errorf("webhook: dedup check: %w", err))
		http.Error(w, "dedup check failed", http.StatusServiceUnavailable)

		return "", 0
	}
	switch state {
	case ClaimAcquired, ClaimDone:
	case ClaimBusy:
		h.reportError(errors.New("webhook: delivery is being processed elsewhere"))
		http.Error(w, "delivery in progress", http.StatusServiceUnavailable)
	default:
		h.reportError(fmt.Errorf("webhook: dedup check: unknown claim state %d", state))
		http.Error(w, "dedup check failed", http.StatusInternalServerError)
	}

	return token, state
}

// releaseClaim drops a claim whose OnEvent did not succeed, with its
// own bound like Complete, so a timed-out OnEvent is still released.
func (h *Handler) releaseClaim(ctx context.Context, dedup TokenDeduper, id, token string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dedupAddTimeout)
	defer cancel()
	if err := dedup.Release(ctx, id, token); err != nil {
		h.reportError(fmt.Errorf("webhook: dedup release: %w", err))
	}
}

func (h *Handler) reportError(err error) {
	apphook.Report(h.opts.OnError, err)
}

// reportForgotten tells OnError when the MemoryDeduper forgot a key that a
// repeat may still need.
func (h *Handler) reportForgotten() {
	if h.memory != nil && h.memory.ForgotTooEarly() {
		h.reportError(errors.New("webhook: the in-memory deduper is full and forgot a key used less than 11 minutes ago, " +
			"so a repeat of that event would run again: raise the capacity of NewMemoryDeduper or use a store"))
	}
}

// optionalClaim lets an event run when the deduper cannot say that it was
// handled: [Options.OnUnknownType] cannot ask for another delivery. It serves
// one delivery.
type optionalClaim struct {
	TokenDeduper
	report func(error)
	held   bool
}

func (c *optionalClaim) Claim(ctx context.Context, id string) (ClaimState, string, error) {
	state, token, err := dedupclaim.Claim(ctx, c.TokenDeduper, id)
	switch {
	case err != nil:
		c.report(fmt.Errorf("webhook: dedup check: %w", err))
	case state == ClaimDone:
		return state, "", nil
	case state == ClaimAcquired:
		c.held = true

		return state, token, nil
	default:
		c.report(fmt.Errorf("webhook: dedup check: the event is not free, state %d", state))
	}

	return ClaimAcquired, "", nil
}

func (c *optionalClaim) Complete(ctx context.Context, id, token string) error {
	if !c.held {
		return nil
	}

	return c.TokenDeduper.Complete(ctx, id, token)
}

func (c *optionalClaim) Release(ctx context.Context, id, token string) error {
	if !c.held {
		return nil
	}

	return c.TokenDeduper.Release(ctx, id, token)
}
