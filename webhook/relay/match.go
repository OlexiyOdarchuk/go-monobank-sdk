package relay

import (
	"errors"
	"math"
	"slices"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
)

// eventTypeStatementItem is the only event type a non-empty filter can
// match.
const eventTypeStatementItem = "StatementItem"

// event is what a filter reads from a webhook body. It is read from the
// raw body, not from webhook.Parse: bank.Transaction cannot tell a field
// that is absent from its zero value, and an event without a field the
// filter tests must not match it (an absent hold is not hold: false).
type event struct {
	statementItem bool

	account     string
	hasAccount  bool
	amount      int64
	hasAmount   bool
	currency    uint16
	hasCurrency bool
	mcc         uint16
	hasMCC      bool
	hold        bool
	hasHold     bool
}

// readEvent reads the fields a filter tests from body. ok is false when
// body is not valid JSON (as readJSON reads it), is not an object with a
// string type, or has one of the keys read here twice in its object.
//
// A field of the wrong type, out of range or null is treated as absent.
// mcc and currencyCode are read as integers that fit 16 bits.
func readEvent(body []byte) (e event, ok bool) {
	tree, err := readJSON(body)
	if err != nil {
		return event{}, false
	}
	root, isObj := tree.(jsonObject)
	if !isObj {
		return event{}, false
	}
	typ, found, single := root.member("type")
	typeName, isString := typ.(string)
	if !found || !single || !isString {
		return event{}, false
	}
	data, _, single := root.member("data")
	if !single {
		return event{}, false
	}
	if typeName != eventTypeStatementItem {
		return event{}, true
	}
	e.statementItem = true

	dataObj, _ := data.(jsonObject)
	account, _, single := dataObj.member("account")
	if !single {
		return event{}, false
	}
	e.account, e.hasAccount = account.(string)

	item, _, single := dataObj.member("statementItem")
	if !single {
		return event{}, false
	}
	itemObj, _ := item.(jsonObject)
	for _, key := range [...]string{"amount", "currencyCode", "mcc", "hold"} {
		v, found, single := itemObj.member(key)
		if !single {
			return event{}, false
		}
		if !found {
			continue
		}
		switch key {
		case "amount":
			e.amount, e.hasAmount = signedInt(v)
		case "currencyCode":
			e.currency, e.hasCurrency = smallInt(v, math.MaxUint16)
		case "mcc":
			e.mcc, e.hasMCC = smallInt(v, math.MaxUint16)
		case "hold":
			e.hold, e.hasHold = v.(bool)
		}
	}

	return e, true
}

// isEmpty reports whether no field of f is set: f passes every event,
// whatever its type.
func (f *Filter) isEmpty() bool {
	return f.Accounts == nil && f.Direction == "" && f.MinAmount == nil &&
		f.MaxAmount == nil && f.CurrencyCodes == nil && f.MCC == nil &&
		f.Categories == nil && f.Hold == nil
}

// matchBody reports whether the webhook body passes f. A body readEvent
// cannot read passes no filter, the empty one included.
func (f *Filter) matchBody(body []byte) bool {
	e, ok := readEvent(body)

	return ok && f.matches(&e)
}

// matches reports whether e passes f. An invalid filter passes nothing:
// a caller that forgot Validate must not get more events than asked
// for, and the checks below assume valid values (a direction they know,
// amounts that are not negative).
func (f *Filter) matches(e *event) bool {
	if f.Validate() != nil {
		return false
	}
	if f.isEmpty() {
		return true
	}
	if !e.statementItem {
		return false
	}
	if f.Accounts != nil && (!e.hasAccount || !slices.Contains(f.Accounts, e.account)) {
		return false
	}
	if f.Direction != "" || f.MinAmount != nil || f.MaxAmount != nil {
		if !e.hasAmount || !f.matchesAmount(e.amount) {
			return false
		}
	}
	if f.CurrencyCodes != nil &&
		(!e.hasCurrency || !slices.Contains(f.CurrencyCodes, currency.Code(e.currency))) {
		return false
	}
	if f.MCC != nil && (!e.hasMCC || !slices.ContainsFunc(f.MCC, func(r MCCRange) bool {
		return r.From <= mcc.Code(e.mcc) && mcc.Code(e.mcc) <= r.To
	})) {
		return false
	}
	if f.Categories != nil &&
		(!e.hasMCC || !slices.Contains(f.Categories, mcc.Code(e.mcc).Category())) {
		return false
	}
	if f.Hold != nil && (!e.hasHold || e.hold != *f.Hold) {
		return false
	}

	return true
}

func (f *Filter) matchesAmount(amount int64) bool {
	switch f.Direction {
	case Credit:
		if amount <= 0 {
			return false
		}
	case Debit:
		if amount >= 0 {
			return false
		}
	}
	abs := absAmount(amount)
	if f.MinAmount != nil && abs < uint64(*f.MinAmount) {
		return false
	}
	if f.MaxAmount != nil && abs > uint64(*f.MaxAmount) {
		return false
	}

	return true
}

// absAmount is |amount| as uint64, so the smallest int64 gives 2^63
// instead of overflowing back to itself.
func absAmount(amount int64) uint64 {
	if amount < 0 {
		return -uint64(amount)
	}

	return uint64(amount)
}

// errOutOfScope is errCode OUT_OF_SCOPE: a target's filter can never
// match together with its key's scope.
var errOutOfScope = errors.New("relay: filter out of scope")

// checkScope reports an error when scope or filter is invalid (wrapping
// errBadFilter), and errOutOfScope when the two can never both match an
// event because of one field. A target then gets the events
// that pass both (scope.matches && filter.matches): its filter narrows
// the scope, never widens it.
func checkScope(scope, filter *Filter) error {
	if err := scope.Validate(); err != nil {
		return err
	}
	if err := filter.Validate(); err != nil {
		return err
	}
	if disjoint(scope, filter) {
		return errOutOfScope
	}

	return nil
}

// disjoint reports whether a and b can never both match an event because
// of one field: no account, currency, code or category in common,
// different directions or hold, or amount ranges that do not overlap.
// When it is false the two may still exclude each other through two
// fields together (a category and a code outside it); the protocol, and
// monobank-rs, check field by field only. Both must be valid.
func disjoint(a, b *Filter) bool {
	minAmount := uint64(0)
	for _, m := range []*int64{a.MinAmount, b.MinAmount} {
		if m != nil {
			minAmount = max(minAmount, uint64(*m))
		}
	}
	maxAmount := uint64(math.MaxUint64)
	for _, m := range []*int64{a.MaxAmount, b.MaxAmount} {
		if m != nil {
			maxAmount = min(maxAmount, uint64(*m))
		}
	}
	mccDisjoint := a.MCC != nil && b.MCC != nil &&
		!slices.ContainsFunc(a.MCC, func(x MCCRange) bool {
			return slices.ContainsFunc(b.MCC, func(y MCCRange) bool {
				return x.From <= y.To && y.From <= x.To
			})
		})

	return noneShared(a.Accounts, b.Accounts) ||
		(a.Direction != "" && b.Direction != "" && a.Direction != b.Direction) ||
		minAmount > maxAmount ||
		noneShared(a.CurrencyCodes, b.CurrencyCodes) ||
		mccDisjoint ||
		noneShared(a.Categories, b.Categories) ||
		(a.Hold != nil && b.Hold != nil && *a.Hold != *b.Hold)
}

// noneShared reports whether both lists are set and have no value in
// common.
func noneShared[T comparable](a, b []T) bool {
	if a == nil || b == nil {
		return false
	}

	return !slices.ContainsFunc(a, func(x T) bool { return slices.Contains(b, x) })
}
