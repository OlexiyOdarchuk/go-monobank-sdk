package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/dedupclaim"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/memdedup"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relayseal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// HopsHeader counts the relays an event went through. Absent is 0; a
// relay sends the value it got plus one, and does not relay an event
// whose value is malformed or 4 or more, unless the event comes again
// with a smaller one.
const HopsHeader = "X-Mono-Relay-Hops"

const (
	// maxHops is the hop limit: an event that has been through this many
	// relays is processed but not relayed again.
	maxHops = 4
	// recordCapacity is how many relayed events the in-memory record
	// keeps, as many as monobank-rs's default deduper.
	recordCapacity = 10_000
	// heldCapacity is how many events not passed on because of their
	// counter are remembered.
	heldCapacity = 10_000
	// hasTimeout and addTimeout are the least time that Record.Has and
	// Record.Add have, also when the store calls before them have used up
	// their limit. A quick store answers Has in it, whatever the deduper took;
	// without the record of Add a queued event would be relayed again after a
	// restart.
	hasTimeout = 500 * time.Millisecond
	addTimeout = time.Second
)

// Configuration errors of [New].
var (
	// ErrInvalidTarget indicates a target whose URL or filter cannot be
	// used. The error names the target by its index, never by its URL.
	ErrInvalidTarget = errors.New("relay: invalid target")
	// ErrInvalidAccounts indicates targets, or an HTTP API to register
	// them with, and no way to tell whose events they get (none of
	// Options.Owner, Options.Accounts and Options.AnyAccount), or an empty
	// id in Options.Accounts.
	ErrInvalidAccounts = errors.New("relay: invalid accounts")
)

// errInsecure marks a target URL that is plain http to another host.
var errInsecure = errors.New("relay: insecure target")

// Target is a program the relay forwards events to.
//
// [Target.LogValue] and [Target.Format] show only the URL's scheme and
// host: the path of a webhook URL is often its secret.
type Target struct {
	// URL is where events are POSTed: an absolute https URL with a host,
	// without user information or a fragment. Plain http is allowed to
	// this machine (localhost, a loopback address), and to other hosts
	// with AllowInsecure.
	URL string
	// Filter selects the events the target gets; the zero Filter passes
	// all of them. It must pass [Filter.Validate].
	Filter Filter
	// Match, when set, must also return true for the target to get an
	// event. It is called only for StatementItem events the SDK parsed,
	// inside the bank's 5 s: keep it quick. Other events never reach a
	// target with Match.
	Match func(*webhook.Response) bool
	// AllowInsecure allows plain http to any host, such as a container
	// network (http://budget:8080/hook). The events travel unencrypted.
	AllowInsecure bool
}

// LogValue implements [slog.LogValuer]: the URL's scheme and host, the
// masked filter, and whether Match is set.
func (t Target) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("url", redact.URL(t.URL)),
		slog.Any("filter", t.Filter),
		slog.Bool("match", t.Match != nil),
		slog.Bool("allowInsecure", t.AllowInsecure),
	)
}

// Format prints, for every verb, the masked view that [Target.LogValue]
// gives slog.
func (t Target) Format(s fmt.State, verb rune) { redact.Format(s, verb, t.LogValue()) }

// Options configures [New].
//
// [Options.LogValue] and [Options.Format] mask the targets' URLs and the
// account ids. Do not keep the options after the relay is built: their fields
// hold the targets' URLs and the secrets as they are.
type Options struct {
	// Targets are the programs events are forwarded to.
	Targets []Target

	// Owner reads the owner's accounts and jars from client-info
	// (accounts[].id and jars[].id; managed clients are other people's
	// FOP accounts and are left out). Usually personal.New(token), with
	// a client of its own. See "Whose events" in the package
	// documentation. ClientInfo is called in a goroutine of the relay and
	// has to return when its context ends: Shutdown waits for it, though
	// not past its own context. It must not call Shutdown with a context
	// that has no deadline: each would wait for the other.
	Owner ClientInfoReader

	// Accounts are more account and jar ids whose events are relayed: a
	// card someone shared with the owner and auxiliary jars, which
	// client-info does not list, or the owner's ids when no event may
	// wait for a read.
	// New copies the list.
	Accounts []string

	// AnyAccount relays the events of every account the token's webhook
	// carries, events without an account, and events of types the SDK
	// does not know yet. Owner and Accounts are then not needed.
	AnyAccount bool

	// Record is optional: a store that remembers the events the relay
	// queued, under the keys described in "Events relayed once" in the
	// package documentation, so the bank's redelivery of an event whose
	// OnEvent failed is not relayed again, also after a restart. It may
	// be the store of the handler's DedupContext: the keys differ. Keep
	// the keys at least webhook.Options.MaxEventAge (24 h).
	//
	// Has and Add each get a context that ends after 2 s, or sooner: for one
	// event they and the check of the handler's deduper may last until 4 s
	// after it arrived or take 2 s together, whichever ends later. Has has at
	// least 0.5 s and Add 1 s. When Has fails, also because of the limit,
	// Forward returns the error and the handler answers 503, a temporary
	// failure, so the bank delivers the event again. The same holds when 3 s
	// have passed since the event arrived and a concurrent delivery of it
	// still holds the key, as one can for as long as a Has that ignores its
	// context runs. When Add fails, the event is already queued; the error
	// goes to OnError.
	//
	// Has and Add are not one atomic step: within the process Forward
	// serializes them per key, but two processes sharing the store could
	// both relay one event. Running several replicas of one relay is out
	// of the protocol's scope.
	Record webhook.ContextDeduper

	// OnError is optional. It receives what the relay cannot answer the
	// bank with: an event dropped for a target, the queue dropped when a
	// target was removed or paused or its key was revoked or expired (once
	// per queue, with the target's id and the number of events), an event
	// in flight then that failed and is not tried again, the queued events
	// that a changed filter or key scope no longer lets through (their
	// number, with the target's id), events dropped before a relay key
	// pulled them (with the key's id), deliveries lost at Shutdown,
	// client-info that could not be read, an event not relayed because it
	// could not be told whose account it is (one report per event, see
	// "Whose events" in the package documentation), a Record.Add that failed; and
	// from the HTTP API, a state file that could not be written and a bank
	// that could not check an account token. The errors name a target by
	// its host or its id only, and hold no credential, path or client
	// address. A panic in it is recovered. It may be called from several
	// goroutines at once.
	//
	// It runs on the goroutine that met the problem, so it should return
	// soon and must not wait for [Relay.Shutdown]: Shutdown waits for the
	// deliveries, and so for an OnError called from one, even past its
	// context, and calls OnError itself for what it dropped. To stop the
	// relay from OnError, call Shutdown in a goroutine of its own.
	//
	// Forward and the HTTP API call it holding no lock that other events or
	// account-token checks need: while it runs only the call that reported
	// waits for it, and it may itself use the Relay, such as its HTTP API. The
	// one exception is by design: a repeat of the same event waits, until 3 s
	// after it arrived. Forward reports what it dropped and a failed Record.Add
	// before the event is done, and a webhook.Handler, unless its NoDedup is
	// set, holds a repeat for as long as Forward runs, so for the owner's
	// client-info too. So the hook must not pass the event it is called for to
	// Forward or to the handler again.
	//
	// [New] may call it too, for a target in the state file that the
	// options no longer allow, and when no lock for the state file can be had
	// (see "One process at a time" in the package documentation), before it
	// has returned the Relay. In that
	// call the hook must not use the Relay it is being built for, not even
	// in a goroutine: let it signal one that stops the Relay once New has
	// returned.
	//
	// Do not send to a channel that may have no reader (for example
	// errCh <- err while main waits in Shutdown): use a buffered channel
	// with a select and default.
	//
	// A call made by Forward, by a request to the HTTP API or by a change
	// of the keys or targets may come, or still be running, after Shutdown
	// has returned: do not close what OnError writes to, such as a log,
	// before it is done.
	OnError func(err error)

	// API is optional: it switches on the relay's HTTP API, served by
	// [Relay.APIHandler]. See "HTTP API" in the package documentation.
	API *APIOptions
}

// LogValue implements [slog.LogValuer]: the targets masked as in
// [Target.LogValue], how many accounts are listed, never their ids.
func (o Options) LogValue() slog.Value {
	targets := make([]any, len(o.Targets))
	for i, t := range o.Targets {
		targets[i] = t
	}

	return slog.GroupValue(
		slog.Any("targets", targets),
		slog.Bool("owner", o.Owner != nil),
		slog.Int("accounts", len(o.Accounts)),
		slog.Bool("anyAccount", o.AnyAccount),
		slog.Bool("record", o.Record != nil),
		apiAttr(o.API),
	)
}

func apiAttr(o *APIOptions) slog.Attr {
	if o == nil {
		return slog.Bool("api", false)
	}

	return slog.Any("api", *o)
}

// Format prints, for every verb, the masked view that [Options.LogValue]
// gives slog.
func (o Options) Format(s fmt.State, verb rune) { redact.Format(s, verb, o.LogValue()) }

// Relay forwards verified events to the targets from [Options.Targets] and
// those registered over its HTTP API. Set it as [webhook.Options.Relay];
// it implements [webhook.Relay]. Build it with
// [New]; it is safe for concurrent use and may serve several handlers.
//
// [Relay.LogValue] and [Relay.Format] show the targets' hosts and
// counters, never their URLs.
type Relay struct {
	targets  []*target
	accounts *accounts // nil: every account
	// owner reads client-info for accounts and for the account-token check,
	// so the two share one limit; nil without Options.Owner.
	owner  *owner
	record webhook.ContextDeduper
	memory *webhook.MemoryDeduper
	// held are the record keys of events not passed on because of their
	// counter. Such an event is passed on, once, when it comes again with a
	// smaller one; its key is removed once the event is recorded.
	held *memdedup.Set
	// recordLocks serializes Forward per record key, so two concurrent
	// deliveries of one event do not both queue it. By design Record and
	// OnError are called under it, and Match when a filter changed
	// meanwhile: a repeat of the event is to find it recorded, and no other
	// event waits for this key.
	recordLocks keylock.Map
	onError     func(error)
	client      *http.Client
	// send makes one attempt; a field so tests can answer in process.
	send func(ctx context.Context, t *target, f *forward) outcome

	// stopping is set once, by Shutdown, while it holds gate.
	stopping atomic.Bool
	// gate is read-held by Forward from its last stop check to its last
	// enqueue, and taken by Shutdown to set stopping: once Shutdown has
	// it, every event that got past the check is queued. No option's
	// function is called under it: Shutdown takes it whatever its context.
	gate sync.RWMutex
	// deadline is when Shutdown stops waiting; zero for none. Written
	// under gate before workers are woken, read by workers under their
	// target's lock after they see stopping.
	deadline atomic.Pointer[time.Time]
	// ctx ends the attempts in flight when Shutdown runs out of time.
	ctx    context.Context
	cancel context.CancelFunc
	// wg counts every goroutine the relay started.
	wg sync.WaitGroup
	// shutdownSem makes a second Shutdown wait for the first; a channel,
	// so the wait can end with the caller's context.
	shutdownSem chan struct{}

	// api is the HTTP API; nil without Options.API.
	api *api
}

// New checks opts and returns a Relay. It starts no goroutines: those
// start with the first event for a target. Its only I/O is locking and
// reading [APIOptions.StateFile], once the options are checked. While
// another process has that file New waits, up to 30 s, and then fails with
// [ErrStateFileInUse]. It has no context: a signal that the program catches
// does not end that wait.
//
// It fails with [ErrInvalidTarget] for a target URL that is not an
// absolute URL with a host, has user information or a fragment, or is
// plain http to another host without AllowInsecure, and for a filter
// that does not pass [Filter.Validate]; and with [ErrInvalidAccounts]
// when there are targets, or an API to register them with, but none of
// Owner, Accounts and AnyAccount, or an id in Accounts is empty; with [ErrInvalidAPIOptions] for API
// options it refuses, and with an error of the state file when the file
// exists but cannot be read, or its directory does not exist (then also
// [fs.ErrNotExist]).
func New(opts Options) (*Relay, error) {
	targets := make([]*target, len(opts.Targets))
	for i, t := range opts.Targets {
		parsed, err := newTarget(t)
		if err != nil {
			return nil, fmt.Errorf("%w %d: %w", ErrInvalidTarget, i, err)
		}
		n := 0
		for _, before := range targets[:i] {
			if before.url == parsed.url {
				n++
			}
		}
		parsed.id = staticTargetID(parsed.url, n)
		targets[i] = parsed
	}
	owner := newOwner(opts.Owner)
	accounts, err := newAccounts(&opts, owner, len(targets) > 0 || opts.API != nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Relay{
		targets:  targets,
		accounts: accounts,
		owner:    owner,
		record:   opts.Record,
		memory:   webhook.NewMemoryDeduper(recordCapacity),
		held:     memdedup.New(heldCapacity),
		onError:  opts.OnError,
		client:   newHTTPClient(),
		ctx:      ctx,
		cancel:   cancel,

		shutdownSem: make(chan struct{}, 1),
	}
	r.send = r.post
	if opts.API != nil {
		a, err := newAPI(opts.API, owner, targets, r.reportError)
		if err != nil {
			cancel()

			return nil, err
		}
		a.stopping, a.moveUnsent = r.Stopping, r.moveUnsent
		r.api = a
		warnings := a.warnings
		a.warnings = nil
		for _, err := range warnings {
			r.reportError(err)
		}
	}

	return r, nil
}

func newTarget(t Target) (*target, error) {
	if t.URL == "" {
		return nil, errors.New("the URL is empty")
	}
	err := webhookurl.Check(t.URL, errors.New("the URL"), errInsecure)
	if errors.Is(err, errInsecure) {
		if !t.AllowInsecure {
			return nil, errors.New("the URL is plain http to another host; set AllowInsecure to allow it")
		}
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if err := t.Filter.Validate(); err != nil {
		return nil, err
	}
	u, err := url.Parse(t.URL)
	if err != nil {
		return nil, errors.New("the URL cannot be parsed")
	}

	return targetAt(u, t), nil
}

// targetAt is the target for t, whose URL is u, without any check.
func targetAt(u *url.URL, t Target) *target {
	return &target{
		url:    t.URL,
		host:   u.Hostname(),
		filter: cloneFilter(t.Filter),
		match:  t.Match,
		wake:   make(chan struct{}, 1),
	}
}

// cloneFilter copies the lists of f, so a caller changing its own
// Target afterwards does not change what the relay sends.
func cloneFilter(f Filter) Filter {
	f.Accounts = cloneSlice(f.Accounts)
	f.CurrencyCodes = cloneSlice(f.CurrencyCodes)
	f.MCC = cloneSlice(f.MCC)
	f.Categories = cloneSlice(f.Categories)
	if f.MinAmount != nil {
		v := *f.MinAmount
		f.MinAmount = &v
	}
	if f.MaxAmount != nil {
		v := *f.MaxAmount
		f.MaxAmount = &v
	}
	if f.Hold != nil {
		v := *f.Hold
		f.Hold = &v
	}

	return f
}

func cloneSlice[T any](s []T) []T {
	if s == nil {
		return nil
	}

	return append(make([]T, 0, len(s)), s...)
}

// Relay implements webhook.Relay.
var _ webhook.Relay = (*Relay)(nil)

// Sealed does nothing: it makes Relay a [webhook.Relay], an interface only
// this module implements.
func (*Relay) Sealed(relayseal.Seal) {}

// ForwardRepeat is Forward for an event the handler has processed before. It
// passes on only one that Forward did not pass on because of its counter of
// relays, see [HopsHeader]. webhook.Handler calls it; the type of its second
// parameter keeps it for this module. A type that embeds *Relay and has a
// Forward of its own does not see such a repeat there, also when that Forward
// pauses.
func (r *Relay) ForwardRepeat(ctx context.Context, _ relayseal.Seal, d *webhook.RelayDelivery) error {
	if r.held == nil || d == nil || !r.held.Has(recordKey(d)) {
		return nil
	}

	return r.Forward(ctx, d)
}

// Stopping reports whether [Relay.Shutdown] has been called. The handler
// then answers every POST 503.
func (r *Relay) Stopping() bool { return r.stopping.Load() }

// Forward queues a verified delivery for every target that wants it, and
// for every relay key that pulls and whose scope lets it through, once per
// event. The handler calls it; see [webhook.Relay]. It returns at
// once and never waits for a target; it may wait for client-info and for a
// concurrent delivery of the same event until 3 s after d.Arrived, and for
// Record.
//
// Who gets the event is decided when it is queued, after these waits: while
// another URL takes the place of a target's, the event is queued for
// exactly one of the two. If that is the old one and it has not attempted the
// event by then, the event moves to the new one.
//
// It returns nil, without queuing anything, for an event nobody wants,
// one at the hop limit (see [HopsHeader]), one of an account whose events are not relayed,
// and one queued before. An event nobody wants any more after the waits is
// not recorded, so a later delivery of it is relayed to those who want it
// then. It returns an error wrapping
// [webhook.ErrShuttingDown] once Shutdown has been called, the error of
// Record.Has, and the end of ctx or of the 3 s while it waits for a
// concurrent delivery of the same event. The handler answers 503, a temporary failure, to each
// of them and 500 to any other error.
func (r *Relay) Forward(ctx context.Context, d *webhook.RelayDelivery) error {
	if ctx == nil {
		return nilctx.Err(ctx)
	}
	if d == nil || (r.api == nil && len(r.targets) == 0) {
		return nil
	}
	key := recordKey(d)
	hops, ok := incomingHops(d.Header)
	if !ok || hops >= maxHops {
		if !r.memory.Has(key) {
			r.held.Add(key)
		}

		return nil
	}
	e := readEvent(d.Body)
	// Only a cheap way out when nobody needs the event: the targets and keys
	// may change while Forward waits below, so enqueueAll chooses anew.
	asked := matchAnswers{}
	if len(r.wanted(&e, d.Event, asked)) == 0 && !r.isPulled(&e) {
		return nil
	}
	sign := d.Header.Get("X-Sign")
	if sign == "" {
		// The handler verified it, so this does not happen.
		return nil
	}
	ok, problem := r.accounts.allow(ctx, &e, d.Arrived)
	if !ok && problem == nil {
		return nil
	}
	if r.Stopping() {
		// Also when it is unknown whose account it is: the bank delivers
		// the event again, and the next instance may tell.
		return webhook.ErrShuttingDown
	}
	if problem != nil {
		r.reportError(problem)

		return nil
	}
	// ctx alone is no limit for this wait: the handler's has no end, and the
	// bank hangs up after 5 s.
	unlock, err := r.recordLocks.LockWithin(ctx, key, keylock.Left(d.Arrived))
	if err != nil {
		// Another delivery of the same event holds the key, and ctx or the
		// time for the wait has ended. It is temporary, as a failing store
		// is: the handler answers 503, and the bank's repeat finds the
		// key free.
		return &relayseal.Temporary{Err: fmt.Errorf("relay: wait for a concurrent delivery of the same event: %w", err)}
	}
	defer unlock()
	if r.memory.Has(key) {
		r.held.Remove(key)

		return nil
	}
	// The handler's limit, which its deduper's check has used too, or a new
	// one.
	ctx = dedupclaim.Share(ctx, d.Arrived)
	if r.record != nil {
		hctx, done := dedupclaim.Begin(ctx, hasTimeout)
		seen, err := r.record.Has(hctx, key)
		done()
		if err != nil {
			// A store that cannot answer now is a temporary failure: the
			// handler answers 503, not 500.
			return &relayseal.Temporary{Err: fmt.Errorf("relay: record check: %w", err)}
		}
		if seen {
			r.held.Remove(key)

			return nil
		}
	}
	f := &forward{
		event: e,
		body:  append([]byte(nil), d.Body...),
		sign:  sign,
		keyID: d.Header.Get("X-Key-Id"),
		hops:  hops + 1,
	}
	q := r.enqueueAll(f, asked)
	for len(q.unasked) > 0 {
		// A changed filter lets the event through to a target whose Match
		// has not seen it. Each round asks new ones, so this ends.
		asked.ask(q.unasked, d.Event)
		q = r.enqueueAll(f, asked)
	}
	if q.stopping {
		// Nothing was queued, so nothing is recorded: the bank's
		// redelivery is relayed by the next instance.
		return webhook.ErrShuttingDown
	}
	for _, t := range q.full {
		r.reportError(queueFullError(t))
	}
	r.reportLosses(q.lost)
	if !q.taken {
		// Nobody needs it any more. A record would keep a later delivery
		// of the event from those who need it by then.
		return nil
	}
	r.memory.Add(key)
	r.held.Remove(key)
	if r.record != nil {
		actx, done := dedupclaim.Begin(context.WithoutCancel(ctx), addTimeout)
		err := r.record.Add(actx, key)
		done()
		if err != nil {
			r.reportError(fmt.Errorf("relay: record a queued event: %w", err))
		}
	}

	return nil
}

// matchAnswers are the answers of the targets' Match about one event. They
// are kept because Match is the caller's function: it is not called under a
// lock, nor twice for one delivery.
type matchAnswers map[*target]bool

// ask asks the Match of ts about parsed. Match reads transactions the SDK
// could parse; other events go only to filters.
func (m matchAnswers) ask(ts []*target, parsed *webhook.Response) {
	for _, t := range ts {
		m[t] = parsed != nil && parsed.Type == webhook.TypeStatementItem && t.match(parsed)
	}
}

// wanted returns the targets whose filter lets e (the body as the bank
// sent it) through, and whose Match, if any, lets parsed through.
func (r *Relay) wanted(e *event, parsed *webhook.Response, asked matchAnswers) []*target {
	if r.api != nil {
		r.api.mu.RLock()
	}
	out, unasked := r.choose(e, asked, time.Now())
	if r.api != nil {
		r.api.mu.RUnlock()
	}
	asked.ask(unasked, parsed)
	for _, t := range unasked {
		if asked[t] {
			out = append(out, t)
		}
	}

	return out
}

// enqueued is what enqueueAll did with an event. With stopping or unasked it
// did nothing.
type enqueued struct {
	// stopping is whether the relay is stopping.
	stopping bool
	// unasked are the targets whose Match has to be asked first.
	unasked []*target
	// taken is whether a queue or a mailbox took the event.
	taken bool
	// full are the targets that lost their oldest delivery to it, and lost
	// is what the mailboxes dropped.
	full []*target
	lost []mailLoss
}

// enqueueAll queues f for every target and puts it in every mailbox that
// gets it now, unless the relay is stopping. The losses are for the caller
// to report: OnError may block or call Shutdown, which waits for the gate
// held here.
func (r *Relay) enqueueAll(f *forward, asked matchAnswers) (q enqueued) {
	// Held from the stop check to the last enqueue, with nothing that
	// waits in between: Shutdown takes the write side to set stopping,
	// so an event never lands in a queue nobody drains.
	r.gate.RLock()
	defer r.gate.RUnlock()
	if r.Stopping() {
		return enqueued{stopping: true}
	}
	// Held from the choice to the last enqueue: a change of the targets
	// comes before both or after both, so when another URL takes a slot the
	// event is queued for exactly one of the two.
	if r.api != nil {
		r.api.mu.RLock()
		defer r.api.mu.RUnlock()
	}
	now := time.Now()
	wanted, unasked := r.choose(&f.event, asked, now)
	if len(unasked) > 0 {
		return enqueued{unasked: unasked}
	}
	for _, t := range wanted {
		taken, dropped := r.enqueue(t, &job{fwd: f, notBefore: now})
		q.taken = q.taken || taken
		if dropped {
			q.full = append(q.full, t)
		}
	}
	if r.api != nil {
		pulled, lost := r.api.pushMail(f, now)
		q.taken, q.lost = q.taken || pulled, lost
	}

	return q
}

// recordKey is the relay's record key of an event:
// "relay|<data.account>|<statementItem.id>", as monobank-rs keys it.
// monobank support (December 2026) said a transaction id is unique
// across the client's accounts, so the id alone identifies a
// transaction; the account stays in the key to match monobank-rs. An
// event without an id, or one the SDK could not parse, is keyed by the
// SHA-256 of the body.
func recordKey(d *webhook.RelayDelivery) string {
	if d.Event != nil && d.Event.Type == webhook.TypeStatementItem && d.Event.Data.Transaction.ID != "" {
		return "relay|" + d.Event.Data.AccountID + "|" + d.Event.Data.Transaction.ID
	}
	sum := sha256.Sum256(d.Body)

	return "relay|sha256:" + hex.EncodeToString(sum[:])
}

// incomingHops reads HopsHeader: absent is 0; ok is false when it is
// repeated or not a plain decimal number.
func incomingHops(h http.Header) (int, bool) {
	values := h.Values(HopsHeader)
	switch len(values) {
	case 0:
		return 0, true
	case 1:
	default:
		return 0, false
	}
	v := values[0]
	if v == "" || len(v) > 9 {
		return 0, false
	}
	for i := range len(v) {
		if v[i] < '0' || v[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(v)

	return n, err == nil
}

// Shutdown stops the relay: from now on the handler answers every POST
// 503 ([webhook.ErrShuttingDown]), so the bank delivers it again later,
// to the next instance of your program, and the queued deliveries get
// until ctx ends to be sent. A read of the owner's client-info is
// cancelled at once. Retries due after ctx's deadline are not
// hurried: they are dropped. When ctx ends first, the attempts in flight
// are cancelled. What is not sent is dropped, counted in
// [TargetStatus.Dropped] and reported to OnError per target.
//
// A delivery the handler is relaying while Shutdown starts is either
// queued before Shutdown takes the queues, and then sent like the rest,
// or answered 503. Shutdown returns when every goroutine of the relay
// has ended: when everything is sent, when all that is left are retries
// due after the deadline, or when ctx ends, then with ctx.Err(). Only a
// read of client-info can be left then, if ClientInfo of [Options.Owner] has
// not returned yet; its late answer is not used. A nil ctx
// is an error, and the relay is not stopped: call Shutdown again with a
// context. Without a deadline it waits for the retries too, up to 11
// minutes.
//
// Deliveries held while the removal of their target or the revocation of
// its key is being saved wait for that save: they are sent if it fails
// before ctx ends, and dropped if it outlasts ctx or succeeds.
//
// An OnError that a delivery called is part of that delivery: Shutdown
// waits for it to return, even past ctx, because it promises that no
// delivery is still being made. It does not wait for an OnError called
// by Forward, by a request to the HTTP API, or by IssueKey, UpdateKey,
// RevokeKey or AdoptExisting: such a report may come after Shutdown has
// returned. It reports what it dropped before it returns, so an OnError
// that blocks there holds it up too.
//
// With [Options.API], the pulls that wait are answered 503 at once, and the
// events waiting to be pulled are dropped and reported per key. Changes of
// keys and targets are refused from now on with [webhook.ErrShuttingDown],
// 503 over HTTP. Shutdown waits for one that is being saved, even past ctx:
// then the state file is not written again, and its lock is given up: the
// next process may have it. A Shutdown that returned at the end of its own
// ctx, while another call was at work, has not given it up.
//
// Call it before http.Server.Shutdown, which does not wait for the
// relay. A second call waits for the first to end (or for its own ctx),
// then finds nothing left. A stopped relay does not start again.
func (r *Relay) Shutdown(ctx context.Context) error {
	if ctx == nil {
		return nilctx.Err(ctx) // the relay goes on
	}
	// Stopped first, whatever happens to ctx below: a Shutdown whose ctx
	// has ended still stops the relay from taking events.
	r.gate.Lock()
	if !r.stopping.Load() {
		if d, ok := ctx.Deadline(); ok {
			r.deadline.Store(&d)
		}
		r.stopping.Store(true)
	}
	r.gate.Unlock()
	// Its answer is of no use now: the events that wait for it get 503.
	readDone := r.owner.stop()

	select {
	case r.shutdownSem <- struct{}{}:
	default:
		select {
		case r.shutdownSem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() { <-r.shutdownSem }()
	// The pulls end first: they wait for events that no longer come.
	var lostMail []mailLoss
	if r.api != nil {
		lostMail = r.api.mail.stop()
	}
	// Also those of an expired key: their workers have to end too.
	for _, g := range r.registrations(false) {
		g.target.signal()
	}

	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	var err error
	select {
	case <-done:
	case <-ctx.Done():
		err = ctx.Err()
		// Ends the attempts in flight; their goroutines then return.
		r.cancel()
		<-done
	}
	r.cancel()
	r.client.CloseIdleConnections()
	if r.api != nil {
		// Later ones are refused, so the state file is not written after
		// this, and the next process may have it.
		r.api.endChanges()
		if r.api.check != nil {
			r.api.check.stop()
		}
		r.api.strictClient.CloseIdleConnections()
		r.api.privilegedClient.CloseIdleConnections()
	}

	for _, g := range r.registrations(false) {
		t := g.target
		t.mu.Lock()
		lost := len(t.waiting)
		t.waiting = nil
		t.dropped += uint64(lost)
		refused := t.takeRefused()
		t.mu.Unlock()
		for _, err := range refused {
			r.reportError(err)
		}
		if lost > 0 {
			r.reportError(fmt.Errorf("relay: %d deliveries to %s not sent before Shutdown ended were dropped",
				lost, banktext.Line(t.host)))
		}
	}
	r.reportLosses(lostMail)

	// Last, because the caller's reader may ignore that it was cancelled.
	select {
	case <-readDone:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TargetStatus is how a target is doing, from [Relay.Targets].
type TargetStatus struct {
	// ID is the target's id, as /relay/v1/targets shows it. For a target
	// from Options.Targets it is the same after a restart.
	ID string
	// Owner is who registered the target: the id of a relay key,
	// "account", "admin", "adopted" (by AdoptExisting), or "static" (from
	// Options.Targets).
	Owner string
	// Host is the target's host, never its path or query, which may be
	// secret.
	Host string
	// Queued counts the deliveries waiting: new ones and retries not due
	// yet.
	Queued int
	// InFlight counts the deliveries being sent now, at most 4.
	InFlight int
	// Delivered counts the events the target accepted with 2xx.
	Delivered uint64
	// Dropped counts the events dropped for the target: failed three
	// times, refused with an answer that is not retried, pushed out of a
	// full queue, no longer let through by a changed filter or key scope,
	// dropped when the target was paused, or not sent before Shutdown
	// ended. Each is in a report to [Options.OnError]; those of a changed
	// filter or scope may be reported later than they are counted.
	Dropped uint64
}

// Targets returns how each target is doing: those of Options.Targets in
// their order, then those registered over HTTP and adopted.
func (r *Relay) Targets() []TargetStatus {
	gs := r.registrations(true)
	out := make([]TargetStatus, len(gs))
	for i, g := range gs {
		t := g.target
		t.mu.Lock()
		out[i] = TargetStatus{
			ID:        t.id,
			Owner:     g.owner,
			Host:      t.host,
			Queued:    len(t.waiting),
			InFlight:  t.inFlight,
			Delivered: t.delivered,
			Dropped:   t.dropped,
		}
		t.mu.Unlock()
	}

	return out
}

// LogValue implements [slog.LogValuer]: each target's host and counters,
// and whether the relay is stopping.
func (r *Relay) LogValue() slog.Value {
	if r == nil {
		return slog.GroupValue()
	}
	status := r.Targets()
	targets := make([]slog.Attr, len(status))
	for i, s := range status {
		targets[i] = slog.Group(strconv.Itoa(i),
			slog.String("id", s.ID),
			slog.String("owner", s.Owner),
			slog.String("host", s.Host),
			slog.Int("queued", s.Queued),
			slog.Int("inFlight", s.InFlight),
			slog.Uint64("delivered", s.Delivered),
			slog.Uint64("dropped", s.Dropped),
		)
	}

	return slog.GroupValue(
		slog.Attr{Key: "targets", Value: slog.GroupValue(targets...)},
		slog.Bool("stopping", r.Stopping()),
	)
}

// Format prints, for every verb, the masked view that [Relay.LogValue]
// gives slog.
func (r *Relay) Format(s fmt.State, verb rune) { redact.Format(s, verb, r.LogValue()) }

// reportError calls OnError. A panic in it is recovered: it must not
// change the answer to the bank, nor end a delivery goroutine and with it
// the process.
func (r *Relay) reportError(err error) {
	if r.onError == nil {
		return
	}
	defer func() { _ = recover() }()
	r.onError(err)
}
