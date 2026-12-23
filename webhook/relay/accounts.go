package relay

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

const (
	// clientInfoInterval is the bank's limit on /personal/client-info:
	// one call per 60 s.
	clientInfoInterval = 60 * time.Second
	// accountsWait is how long after a delivery arrived it may still wait
	// for the owner's accounts: the bank hangs up after 5 s, and the key
	// may have taken part of that already.
	accountsWait = 3 * time.Second
	// notOwnerLimit is how many ids known not to be the owner's are
	// remembered.
	notOwnerLimit = 1024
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
// in.
func (a *accounts) allow(ctx context.Context, e *event, arrived time.Time, report func(error)) bool {
	if a == nil {
		return true
	}
	if !e.statementItem || !e.hasAccount || e.account == "" {
		return false
	}
	if _, ok := a.extra[e.account]; ok {
		return true
	}
	if a.owner == nil {
		return false
	}

	return a.owner.contains(ctx, e.account, arrived, report)
}

// owner holds the owner's account and jar ids from client-info, read
// when an event names an account not known yet and the bank's limit
// allows a call.
type owner struct {
	reader ClientInfoReader
	// sem lets one read run at a time; the others wait for its list.
	// OnError is called only after it is released.
	sem chan struct{}

	// Guarded by sem.
	ids map[string]struct{}
	// id is the owner's clientId from the last read; "" until one
	// succeeded.
	id string
	// notOwner holds ids a read did not list although it started after
	// their event arrived: an id never changes owner, so they are not
	// read for again.
	notOwner    *recent
	lastAttempt time.Time
}

// contains reports whether account is the owner's. When it cannot be
// told (the list could not be read, or the last read was under 60 s
// ago), the answer is no: the event is processed but not passed on.
// It waits until 3 s after arrived at most.
func (o *owner) contains(ctx context.Context, account string, arrived time.Time, report func(error)) bool {
	ctx, cancel := context.WithDeadline(ctx, arrived.Add(accountsWait))
	defer cancel()
	select {
	case o.sem <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	ok, reportErr := func() (bool, error) {
		defer func() { <-o.sem }()
		return o.containsLocked(ctx, account, arrived)
	}()
	if reportErr != nil {
		report(reportErr)
	}

	return ok
}

// containsLocked is the body of contains with o.sem held. A report is
// returned for the caller to pass to OnError once o.sem is released.
func (o *owner) containsLocked(ctx context.Context, account string, arrived time.Time) (bool, error) {
	if _, ok := o.ids[account]; ok {
		return true, nil
	}
	if o.notOwner.has(account) {
		return false, nil
	}
	now := time.Now()
	if !o.lastAttempt.IsZero() && now.Sub(o.lastAttempt) < clientInfoInterval {
		return false, nil
	}
	o.lastAttempt = now
	info, err := o.reader.ClientInfo(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
			return false, errors.New("relay: reading the owner's accounts from client-info took too long; " +
				"events of accounts not known yet are not relayed until a later read")
		}

		return false, fmt.Errorf("relay: the owner's accounts could not be read from client-info; "+
			"events of accounts not known yet are not relayed until a later read: %w", err)
	}
	if info == nil {
		return false, nil
	}
	o.remember(info)
	if _, ok := o.ids[account]; ok {
		return true, nil
	}
	// A read that started before the event arrived may predate a jar
	// made just now; only a later one tells the id is someone else's.
	if !now.Before(arrived) {
		o.notOwner.add(account)
	}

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

// remember keeps what a read of client-info tells; o.sem is held.
func (o *owner) remember(info *bank.ClientInfo) {
	ids := make(map[string]struct{}, len(info.Accounts)+len(info.Jars))
	for _, acc := range info.Accounts {
		ids[acc.AccountID] = struct{}{}
	}
	for _, jar := range info.Jars {
		ids[jar.ID] = struct{}{}
	}
	o.ids = ids
	o.id = info.ID
}

// clientID returns the owner's clientId, read from client-info when no
// read has succeeded yet, under the same limit of one read a minute as
// the account rule. ok is false when it could not be read. ctx ends the
// wait for a read in progress, but not a read started here: its answer
// also decides whose events are relayed, and the next read is a minute
// away, so it must not depend on one API client staying connected.
func (o *owner) clientID(ctx context.Context, report func(error)) (string, bool) {
	select {
	case o.sem <- struct{}{}:
	case <-ctx.Done():
		return "", false
	}
	id, ok, reportErr := func() (string, bool, error) {
		defer func() { <-o.sem }()
		return o.clientIDLocked(ctx)
	}()
	if reportErr != nil {
		report(reportErr)
	}

	return id, ok
}

// clientIDLocked is the body of clientID with o.sem held. A report is
// returned for the caller to pass to OnError once o.sem is released.
func (o *owner) clientIDLocked(ctx context.Context) (string, bool, error) {
	if o.id != "" {
		return o.id, true, nil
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

	return o.id, o.id != "", nil
}
