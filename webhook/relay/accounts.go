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
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retrywait"
)

const (
	// clientInfoInterval is the bank's limit on /personal/client-info:
	// one call per 60 s.
	clientInfoInterval = 60 * time.Second
	// accountsWait is how long after a delivery arrived it may still wait
	// for the owner's accounts: the bank hangs up after 5 s, and the key
	// may have taken part of that already.
	accountsWait = 3 * time.Second
	// minReadTime is how much of that has to be left for a read to start: a
	// shorter one would most likely fail, and use up the read of the minute.
	minReadTime = 500 * time.Millisecond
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
// have a target, from code or registered over HTTP.
func newAccounts(opts *Options, forwards bool) (*accounts, error) {
	if opts.AnyAccount {
		return nil, nil
	}
	if forwards && opts.Owner == nil && len(opts.Accounts) == 0 {
		return nil, fmt.Errorf("%w: relay targets, also those registered over the HTTP API, need the accounts whose events they get: "+
			"Owner (the owner's accounts and jars), Accounts, or AnyAccount", ErrInvalidAccounts)
	}
	a := &accounts{extra: make(map[string]struct{}, len(opts.Accounts))}
	for i, id := range opts.Accounts {
		if id == "" {
			return nil, fmt.Errorf("%w: id %d is empty", ErrInvalidAccounts, i)
		}
		a.extra[id] = struct{}{}
	}
	if opts.Owner != nil {
		a.owner = &owner{
			reader:   opts.Owner,
			sem:      make(chan struct{}, 1),
			notOwner: newRecent(notOwnerLimit),
		}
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
// allows a call.
type owner struct {
	reader ClientInfoReader
	// sem lets one read run at a time; the others wait for its list. What
	// a read has to report is returned, for the caller to pass to OnError
	// once sem is free: a slow OnError must not hold up the next read.
	sem chan struct{}
	// lastAttempt is when the last read began; sem guards it.
	lastAttempt time.Time

	// mu guards what the reads have told: ids, id and notOwner. It is held
	// for a look or a change only, never during a read, so an account known
	// already is answered at once.
	mu  sync.Mutex
	ids map[string]struct{}
	// id is the owner's clientId from the last read; "" until one
	// succeeded.
	id string
	// notOwner holds ids a read did not list although it started after
	// their event arrived: an id never changes owner, so they are not
	// read for again.
	notOwner *recent
}

// look reports whether account is the owner's, and whether that is known.
func (o *owner) look(account string) (owned, known bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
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
	select {
	case o.sem <- struct{}{}:
		defer func() { <-o.sem }()
	case <-ctx.Done():
	}
	// Again: a read may have ended meanwhile.
	if owned, known := o.look(account); known {
		return owned, nil
	}
	// Also when sem was free: select picks either.
	if deadline, _ := ctx.Deadline(); ctx.Err() != nil || time.Until(deadline) < minReadTime {
		return false, errAccountLate
	}
	now := time.Now()
	if !o.lastAttempt.IsZero() && now.Sub(o.lastAttempt) < clientInfoInterval {
		return false, errAccountNotDue
	}
	o.lastAttempt = now
	info, err := o.reader.ClientInfo(ctx)
	if err != nil {
		// A client that was waiting to retry returns the deadline together
		// with the bank's answer; the answer is the reason to report.
		var apiErr *monobank.APIError
		late := errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil && !errors.As(err, &apiErr)
		// The SDK's limiter refuses a wait past the deadline at once.
		if late || retrywait.OnlyPastDeadline(err) {
			return false, errors.New("relay: reading the owner's accounts from client-info took too long; " +
				"events of accounts not known yet are not relayed until a later read")
		}

		return false, fmt.Errorf("relay: the owner's accounts could not be read from client-info; "+
			"events of accounts not known yet are not relayed until a later read: %w", err)
	}
	if info == nil {
		return false, errors.New("relay: the owner's accounts could not be read from client-info: the answer is empty; " +
			"events of accounts not known yet are not relayed until a later read")
	}
	o.remember(info)
	if owned, _ := o.look(account); owned {
		return true, nil
	}
	// The read began after the event arrived (now is not before arrived), so
	// it is not older than a jar made just before the event: the id is
	// someone else's.
	o.mu.Lock()
	o.notOwner.add(account)
	o.mu.Unlock()

	return false, nil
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
// is incomplete or a jar was closed, stays the owner's.
func (o *owner) remember(info *bank.ClientInfo) {
	o.mu.Lock()
	defer o.mu.Unlock()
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

// knownID is the owner's clientId; "" until a read succeeded.
func (o *owner) knownID() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.id
}

// clientID returns the owner's clientId, read from client-info when no
// read has succeeded yet, under the same limit of one read a minute as
// the account rule. ok is false when it could not be read; problem is then
// what the caller is to report, if anything. ctx ends the
// wait for a read in progress, but not a read started here: its answer
// also decides whose events are relayed, and the next read is a minute
// away, so it must not depend on one API client staying connected.
func (o *owner) clientID(ctx context.Context) (id string, ok bool, problem error) {
	if id := o.knownID(); id != "" {
		return id, true, nil
	}
	select {
	case o.sem <- struct{}{}:
	case <-ctx.Done():
		return "", false, nil
	}
	defer func() { <-o.sem }()
	if id := o.knownID(); id != "" {
		return id, true, nil
	}
	now := time.Now()
	if !o.lastAttempt.IsZero() && now.Sub(o.lastAttempt) < clientInfoInterval {
		return "", false, nil
	}
	o.lastAttempt = now
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bankCheckTimeout)
	defer cancel()
	info, err := o.reader.ClientInfo(ctx)
	if err != nil || info == nil {
		return "", false, errors.New("relay: the owner's clientId could not be read from client-info; " +
			"account tokens cannot be checked until a later read")
	}
	o.remember(info)

	return info.ID, info.ID != "", nil
}
