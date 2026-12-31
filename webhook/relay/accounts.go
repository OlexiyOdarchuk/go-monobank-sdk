package relay

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retrywait"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

const (
	// clientInfoInterval is the bank's limit on /personal/client-info:
	// one call per 60 s.
	clientInfoInterval = 60 * time.Second
	// accountsWait is how long after a delivery arrived it may still wait
	// for the owner's accounts: the bank hangs up after 5 s, and the key
	// may have taken part of that already.
	accountsWait = 3 * time.Second
	// minReadTime is how much of that has to be left for an event to start a
	// read, as in monobank-rs.
	minReadTime = 100 * time.Millisecond
	// readTimeout bounds a read, which goes on without its event.
	readTimeout = 5 * time.Second
	// notOwnerLimit is how many ids known not to be the owner's are
	// remembered.
	notOwnerLimit = 1024
)

// Why an event was not relayed although nobody could say whose account it is.
// The text goes to OnError, so it names no account.
var (
	errAccountLate = errors.New("relay: an event was not relayed: it was not known in time " +
		"whether its account is the owner's")
	errAccountNotDue = errors.New("relay: an event was not relayed: its account is not known, " +
		"and client-info was read less than a minute ago")
)

// ClientInfoReader reads the account owner's client-info: [Options.Owner].
// *personal.Client implements it.
type ClientInfoReader interface {
	ClientInfo(ctx context.Context) (*bank.ClientInfo, error)
}

// accounts is whose events a relay passes on (maintainer, 2026-12-17):
// the listed ids, and the owner's from client-info. A nil *accounts
// passes every event.
type accounts struct {
	extra map[string]struct{}
	owner *owner // nil without Options.Owner
}

// newAccounts is the rule of opts. forwards is whether the relay may ever
// have a target, from code or registered over HTTP. o is the owner of opts.
func newAccounts(opts *Options, o *owner, forwards bool) (*accounts, error) {
	if opts.AnyAccount {
		return nil, nil
	}
	if forwards && opts.Owner == nil && len(opts.Accounts) == 0 {
		return nil, fmt.Errorf("%w: relay targets, also those registered over the HTTP API, need the accounts whose events they get: "+
			"Owner (the owner's accounts and jars), Accounts, or AnyAccount", ErrInvalidAccounts)
	}
	a := &accounts{extra: make(map[string]struct{}, len(opts.Accounts)), owner: o}
	for i, id := range opts.Accounts {
		if id == "" {
			return nil, fmt.Errorf("%w: id %d is empty", ErrInvalidAccounts, i)
		}
		a.extra[id] = struct{}{}
	}

	return a, nil
}

// allow reports whether the event's account, its data.account as the
// filters read it from the body, is one whose events are passed on. An
// event without a readable account (a type the SDK does not know yet, an
// account missing, repeated, not a string or empty) is passed on only by
// a nil *accounts, and causes no read. arrived is when the delivery came
// in. When it cannot be told whose account it is, the answer is no and
// problem says why, for the caller to report.
func (a *accounts) allow(ctx context.Context, e *event, arrived time.Time) (ok bool, problem error) {
	if a == nil {
		return true, nil
	}
	if !e.statementItem || !e.hasAccount || e.account == "" {
		return false, nil
	}
	if _, ok := a.extra[e.account]; ok {
		return true, nil
	}
	if a.owner == nil {
		return false, nil
	}

	return a.owner.contains(ctx, e.account, arrived)
}

// owner holds the owner's account and jar ids from client-info, read
// when an event names an account not known yet and the bank's limit
// allows a call. The account-token check takes the clientId from the same
// reads.
type owner struct {
	reader ClientInfoReader

	// mu guards what follows. It is held for a look or a change only, never
	// during a read, so an account known already is answered at once.
	mu  sync.Mutex
	ids map[string]struct{}
	// id is the owner's clientId from the last read; "" until one
	// succeeded.
	id string
	// notOwner holds ids a read did not list although it started after
	// their event arrived: an id never changes owner, so they are not
	// read for again.
	notOwner *recent
	// last is the last read, in progress or not; nil before the first.
	last    *ownerRead
	stopped bool
}

// ownerRead is a read of client-info. It has a goroutine of its own and
// goes on when those who wait for it give up: the next read is a minute
// away, and the answer serves later events too.
type ownerRead struct {
	began  time.Time
	cancel context.CancelFunc
	// asked are the accounts of events that arrived before the read began:
	// those it does not list are someone else's. owner.mu guards it.
	asked []string
	// done is closed when the read has ended and its answer is kept. err is
	// set before.
	done chan struct{}
	err  error
}

func (r *ownerRead) running() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

// newOwner is nil without a reader.
func newOwner(reader ClientInfoReader) *owner {
	if reader == nil {
		return nil
	}

	return &owner{reader: reader, notOwner: newRecent(notOwnerLimit)}
}

// look reports whether account is the owner's, and whether that is known.
func (o *owner) look(account string) (owned, known bool) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.lookLocked(account)
}

func (o *owner) lookLocked(account string) (owned, known bool) {
	if _, ok := o.ids[account]; ok {
		return true, true
	}

	return false, o.notOwner.has(account)
}

// contains reports whether account is the owner's. A known account is
// answered whatever ctx and the time say. When it cannot be told (the time
// ran out, the list could not be read, or the last read was under 60 s
// ago), the answer is no: the event is processed but not passed on, and
// problem says why. It waits until 3 s after arrived at most, and starts no
// read with less than minReadTime left.
func (o *owner) contains(ctx context.Context, account string, arrived time.Time) (ok bool, problem error) {
	if owned, known := o.look(account); known {
		return owned, nil
	}
	ctx, cancel := context.WithDeadline(ctx, arrived.Add(accountsWait)) // or ctx's own, if it is earlier
	defer cancel()
	r, problem := o.readFor(ctx, account, arrived)
	if r != nil {
		select {
		case <-r.done:
			problem = r.err
			if problem == nil {
				// It began before the event arrived, and may predate a jar
				// made just now.
				problem = errAccountNotDue
			}
		case <-ctx.Done():
			problem = errAccountLate
		}
	}
	// Again: a read may have ended meanwhile.
	if owned, known := o.look(account); known {
		return owned, nil
	}

	return false, problem
}

// readFor returns the read an event of account has to wait for: the one in
// progress, or a new one. Without either, problem says why.
func (o *owner) readFor(ctx context.Context, account string, arrived time.Time) (r *ownerRead, problem error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, known := o.lookLocked(account); known {
		return nil, nil // since the caller looked
	}
	if o.last == nil || !o.last.running() {
		if deadline, _ := ctx.Deadline(); ctx.Err() != nil || time.Until(deadline) < minReadTime {
			return nil, errAccountLate
		}
		if !o.begin(ctx) {
			if o.last != nil && o.last.err != nil {
				// The events that waited may have left before it failed.
				return nil, fmt.Errorf("%w; that read failed: %w", errAccountNotDue, o.last.err)
			}

			return nil, errAccountNotDue
		}
	}
	if !o.last.began.Before(arrived) {
		o.last.asked = append(o.last.asked, account)
	}

	return o.last, nil
}

// begin starts a read, unless the last one began under a minute ago or the
// relay is stopping; it reports whether it did. None is in progress, and
// o.mu is held. The read keeps the values of ctx, but not its end.
func (o *owner) begin(ctx context.Context) bool {
	now := time.Now()
	if o.stopped || o.last != nil && now.Sub(o.last.began) < clientInfoInterval {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
	r := &ownerRead{began: now, cancel: cancel, done: make(chan struct{})}
	o.last = r
	go o.read(ctx, r)

	return true
}

// read makes the read r and keeps its answer.
func (o *owner) read(ctx context.Context, r *ownerRead) {
	var info *bank.ClientInfo
	// Stays if the reader ends the goroutine with runtime.Goexit.
	err := errors.New("relay: the owner's accounts could not be read from client-info; " +
		"events of accounts not known yet are not relayed until a later read: ClientInfo did not return")
	defer func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if info != nil {
			o.remember(info)
		}
		if err == nil {
			for _, account := range r.asked {
				if _, known := o.lookLocked(account); !known {
					o.notOwner.add(account)
				}
			}
		}
		r.asked, r.err = nil, err
		close(r.done)
	}()
	defer r.cancel()
	info, err = readClientInfo(ctx, o.reader)
}

// readClientInfo calls reader; its error is what an event reports. An
// answer without accounts is returned with an error: the owner has one at
// least, so it is no list that an account can be missing from, but the ids
// it does name are the owner's.
func readClientInfo(ctx context.Context, reader ClientInfoReader) (info *bank.ClientInfo, err error) {
	defer func() {
		// net/http recovers a panic of its own goroutines only.
		if p := recover(); p != nil {
			info, err = nil, fmt.Errorf("relay: the owner's accounts could not be read from client-info; "+
				"events of accounts not known yet are not relayed until a later read: ClientInfo panicked: %v", p)
		}
	}()
	// One read is one request: the bank allows one a minute. A reader of the
	// caller's own may make other calls with the context, so it gets no mark.
	if _, ok := reader.(*personal.Client); ok {
		ctx = noretry.With(ctx)
	}
	info, err = reader.ClientInfo(ctx)
	if err != nil {
		// A client that was waiting to retry returns the deadline together
		// with the bank's answer; the answer is the reason to report.
		var apiErr *monobank.APIError
		late := errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil && !errors.As(err, &apiErr)
		// The SDK's limiter refuses a wait past the deadline at once.
		if late || retrywait.OnlyPastDeadline(err) {
			return nil, errors.New("relay: reading the owner's accounts from client-info took too long; " +
				"events of accounts not known yet are not relayed until a later read")
		}

		return nil, fmt.Errorf("relay: the owner's accounts could not be read from client-info; "+
			"events of accounts not known yet are not relayed until a later read: %w", err)
	}
	if info == nil {
		return nil, errors.New("relay: the owner's accounts could not be read from client-info: the answer is empty; " +
			"events of accounts not known yet are not relayed until a later read")
	}
	if len(info.Accounts) == 0 {
		return info, errors.New("relay: the owner's accounts could not be read from client-info: the answer has no accounts; " +
			"events of accounts not known yet are not relayed until a later read")
	}

	return info, nil
}

// stop cancels a read in progress; none starts from then on. The channel is
// closed when that read has ended, or already if there is none.
func (o *owner) stop() (done <-chan struct{}) {
	none := make(chan struct{})
	close(none)
	if o == nil {
		return none
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.stopped = true
	if o.last == nil {
		return none
	}
	o.last.cancel()

	return o.last.done
}

// recent is a set of at most limit ids; the oldest goes first.
type recent struct {
	limit int
	order *list.List
	index map[string]*list.Element
}

func newRecent(limit int) *recent {
	return &recent{limit: limit, order: list.New(), index: make(map[string]*list.Element)}
}

func (r *recent) has(id string) bool {
	_, ok := r.index[id]

	return ok
}

func (r *recent) add(id string) {
	if r.has(id) {
		return
	}
	r.index[id] = r.order.PushBack(id)
	if r.order.Len() > r.limit {
		oldest := r.order.Front()
		r.order.Remove(oldest)
		if s, ok := oldest.Value.(string); ok {
			delete(r.index, s)
		}
	}
}

// remember adds what a read of client-info tells to what is known. An id
// never changes owner, so one that a later answer does not list, because it
// is incomplete or a jar was closed, stays the owner's. o.mu is held.
func (o *owner) remember(info *bank.ClientInfo) {
	if o.ids == nil {
		o.ids = make(map[string]struct{}, len(info.Accounts)+len(info.Jars))
	}
	for _, acc := range info.Accounts {
		o.ids[acc.AccountID] = struct{}{}
	}
	for _, jar := range info.Jars {
		o.ids[jar.ID] = struct{}{}
	}
	if info.ID != "" {
		o.id = info.ID
	}
}

// clientID returns the owner's clientId, read from client-info when no
// read has succeeded yet, under the same limit of one read a minute as
// the account rule. ok is false when it could not be read; problem is then
// what the caller is to report, if anything: only the one that started the
// read has something. ctx ends the wait for another's read. The one who
// started it waits for its end, 5 s at most if the reader follows its
// context, to report a failure also when
// the API client has left.
func (o *owner) clientID(ctx context.Context) (id string, ok bool, problem error) {
	o.mu.Lock()
	if o.id != "" {
		defer o.mu.Unlock()

		return o.id, true, nil
	}
	began := false
	if o.last == nil || !o.last.running() {
		if began = o.begin(ctx); !began {
			o.mu.Unlock()

			return "", false, nil
		}
	}
	r := o.last
	o.mu.Unlock()
	if began {
		<-r.done
	} else {
		select {
		case <-r.done:
		case <-ctx.Done():
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.id != "":
		return o.id, true, nil
	// A read that Shutdown cancelled has not failed.
	case !began || o.stopped || r.err == nil:
		return "", false, nil
	default:
		return "", false, errors.New("relay: the owner's clientId could not be read from client-info; " +
			"account tokens cannot be checked until a later read")
	}
}
