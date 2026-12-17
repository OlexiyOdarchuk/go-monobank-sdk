// Package relay holds the event filter of the webhook relay protocol
// relay/1, shared with monobank-rs: which personal webhook events a
// program behind a relay receives. Both SDKs select the same events with
// the same filter.
//
// A [Filter] is written in code or read from JSON with
// [Filter.UnmarshalJSON], which refuses what the protocol refuses: an
// unknown field, a key that appears twice, null, a list with no values,
// a value out of range. A typo therefore never widens what a program
// receives.
package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
)

// Direction is whether money came in or went out: the direction field of
// a [Filter].
type Direction string

const (
	// Credit selects money in: an amount above zero.
	Credit Direction = "credit"
	// Debit selects money out: an amount below zero.
	Debit Direction = "debit"
)

// MCCRange is one entry of [Filter.MCC]: the merchant category codes from
// From to To, both included. A single code has From equal to To. In JSON
// a single code is a number (5411) and a range a pair ([5811, 5814]).
type MCCRange struct {
	From mcc.Code
	To   mcc.Code
}

// Filter selects personal webhook events (protocol relay/1).
//
// A field that is nil (or "" for Direction) is not set and matches every
// event. The values of one field are alternatives; all fields that are
// set must match. The zero Filter, {} in JSON, passes every event.
//
//	Field          JSON           Matches
//	Accounts       accounts       data.account: a card account or a jar
//	Direction      direction      Credit: amount > 0; Debit: amount < 0; 0 matches neither
//	MinAmount      minAmount      |amount| >= MinAmount, in minor units of the account's currency
//	MaxAmount      maxAmount      |amount| <= MaxAmount
//	CurrencyCodes  currencyCodes  statementItem.currencyCode as the bank sent it
//	MCC            mcc            statementItem.mcc (not originalMcc)
//	Categories     categories     the [mcc.Category] of statementItem.mcc, by name
//	Hold           hold           statementItem.hold
//
// An event without a field the filter tests does not match it, and an
// event whose type is not StatementItem matches only the zero Filter.
//
// A list that is set but has no values is not "match nothing": it is
// invalid, and so are MinAmount above MaxAmount, negative amounts,
// currency codes outside 0–999, codes outside 0–9999, a range whose From
// is above its To and an unknown category. See [Filter.Validate].
//
// Filtering selects events, it never changes them. Account ids are
// masked by [Filter.LogValue] and [Filter.Format].
//
// Use Filter as a named field, not an embedded one: its MarshalJSON
// would be promoted and write only the filter, so
// struct{ relay.Filter; URL string } marshals to {}.
type Filter struct {
	Accounts      []string
	Direction     Direction
	MinAmount     *int64
	MaxAmount     *int64
	CurrencyCodes []currency.Code
	MCC           []MCCRange
	Categories    []mcc.Category
	Hold          *bool
}

const (
	maxCurrencyCode = 999
	maxMCC          = 9999
)

// errBadFilter is wrapped by every error about a filter's content: errCode
// BAD_FILTER in the protocol.
var errBadFilter = errors.New("relay: bad filter")

// knownCategories are the names a filter accepts: every category of the
// shared MCC table, as mcc.Category and monobank-types' Category::as_str
// write them.
var knownCategories = []mcc.Category{
	mcc.CategoryUnknown,
	mcc.CategoryAgriculture,
	mcc.CategoryContracted,
	mcc.CategoryTransport,
	mcc.CategoryFuel,
	mcc.CategoryUtilities,
	mcc.CategoryRetail,
	mcc.CategoryGroceries,
	mcc.CategoryClothing,
	mcc.CategoryEntertain,
	mcc.CategoryRestaurants,
	mcc.CategoryHotels,
	mcc.CategoryHealth,
	mcc.CategoryEducation,
	mcc.CategoryProfessional,
	mcc.CategoryFinancial,
	mcc.CategoryTransfer,
	mcc.CategoryGovernment,
	mcc.CategoryTelecom,
	mcc.CategoryCharity,
}

const (
	expectAccounts   = "a list of account or jar ids"
	expectDirection  = `"credit" or "debit"`
	expectAmount     = "an integer from 0 to 9223372036854775807"
	expectCurrencies = "a list of integers from 0 to 999"
	expectMCC        = "a list of codes from 0 to 9999 and [from, to] ranges"
	expectCategories = "a list of category names of the MCC table"
	expectHold       = "true or false"
)

// fieldError names the field and what it takes, never a value from the
// filter: a value may be an account id.
func fieldError(name, expected string) error {
	return fmt.Errorf("%w: the field %q must be %s", errBadFilter, name, expected)
}

func emptyListError(name string) error {
	return fmt.Errorf("%w: the field %q must have at least one value (leave it out to match all)",
		errBadFilter, name)
}

// Validate reports whether f keeps the rules of the protocol. Every
// error it returns names the field, never a value.
func (f Filter) Validate() error {
	if f.Accounts != nil && len(f.Accounts) == 0 {
		return emptyListError("accounts")
	}
	switch f.Direction {
	case "", Credit, Debit:
	default:
		return fieldError("direction", expectDirection)
	}
	if f.MinAmount != nil && *f.MinAmount < 0 {
		return fieldError("minAmount", expectAmount)
	}
	if f.MaxAmount != nil && *f.MaxAmount < 0 {
		return fieldError("maxAmount", expectAmount)
	}
	if f.MinAmount != nil && f.MaxAmount != nil && *f.MinAmount > *f.MaxAmount {
		return fmt.Errorf("%w: the field \"minAmount\" is above \"maxAmount\"", errBadFilter)
	}
	if f.CurrencyCodes != nil && len(f.CurrencyCodes) == 0 {
		return emptyListError("currencyCodes")
	}
	for _, c := range f.CurrencyCodes {
		if c < 0 || c > maxCurrencyCode {
			return fieldError("currencyCodes", expectCurrencies)
		}
	}
	if f.MCC != nil && len(f.MCC) == 0 {
		return emptyListError("mcc")
	}
	for _, r := range f.MCC {
		if r.From < 0 || r.To < 0 || r.From > maxMCC || r.To > maxMCC {
			return fieldError("mcc", expectMCC)
		}
		if r.From > r.To {
			return fmt.Errorf("%w: the field \"mcc\" has a range whose first code is above its last",
				errBadFilter)
		}
	}
	if f.Categories != nil && len(f.Categories) == 0 {
		return emptyListError("categories")
	}
	for _, c := range f.Categories {
		if !knownCategory(c) {
			return fieldError("categories", expectCategories)
		}
	}

	return nil
}

func knownCategory(c mcc.Category) bool {
	for _, k := range knownCategories {
		if c == k {
			return true
		}
	}

	return false
}

// UnmarshalJSON reads a filter with the rules of the protocol, stricter
// than encoding/json: field names are case-sensitive and must be known; a
// key may not appear twice in any object, nested ones included; null is
// refused, not read as "not set"; numbers must be integers written
// without a fraction, exponent or "-0"; a \u escape of half a UTF-16
// surrogate pair is refused, not read as U+FFFD; and the result must pass
// [Filter.Validate]. On error f is left unchanged.
func (f *Filter) UnmarshalJSON(data []byte) error {
	parsed, err := parseFilter(data)
	if err != nil {
		return err
	}
	*f = parsed

	return nil
}

func parseFilter(data []byte) (Filter, error) {
	tree, err := readJSON(data)
	if err != nil {
		return Filter{}, fmt.Errorf("%w: the filter is not valid JSON", errBadFilter)
	}
	// Checked over the whole tree before any field is read, so a repeat
	// is reported as one whatever else is wrong, as in monobank-rs.
	if hasRepeatedKey(tree) {
		return Filter{}, fmt.Errorf("%w: the filter has a key more than once", errBadFilter)
	}
	obj, ok := tree.(jsonObject)
	if !ok {
		return Filter{}, fmt.Errorf("%w: the filter must be a JSON object", errBadFilter)
	}
	var f Filter
	for _, m := range obj {
		if err := f.readField(m.key, m.value); err != nil {
			return Filter{}, err
		}
	}
	if err := f.Validate(); err != nil {
		return Filter{}, err
	}

	return f, nil
}

func (f *Filter) readField(name string, v any) error {
	switch name {
	case "accounts":
		accounts, err := readList(name, v, expectAccounts, func(e any) (string, bool) {
			s, ok := e.(string)
			return s, ok
		})
		if err != nil {
			return err
		}
		f.Accounts = accounts
	case "direction":
		s, _ := v.(string)
		switch d := Direction(s); d {
		case Credit, Debit:
			f.Direction = d
		default:
			return fieldError(name, expectDirection)
		}
	case "minAmount", "maxAmount":
		n, ok := nonNegativeInt(v)
		if !ok {
			return fieldError(name, expectAmount)
		}
		if name == "minAmount" {
			f.MinAmount = &n
		} else {
			f.MaxAmount = &n
		}
	case "currencyCodes":
		codes, err := readList(name, v, expectCurrencies, func(e any) (currency.Code, bool) {
			u, ok := smallInt(e, maxCurrencyCode)
			return currency.Code(u), ok
		})
		if err != nil {
			return err
		}
		f.CurrencyCodes = codes
	case "mcc":
		ranges, err := readList(name, v, expectMCC, readMCCEntry)
		if err != nil {
			return err
		}
		f.MCC = ranges
	case "categories":
		categories, err := readList(name, v, expectCategories, func(e any) (mcc.Category, bool) {
			s, ok := e.(string)
			return mcc.Category(s), ok && knownCategory(mcc.Category(s))
		})
		if err != nil {
			return err
		}
		f.Categories = categories
	case "hold":
		b, ok := v.(bool)
		if !ok {
			return fieldError(name, expectHold)
		}
		f.Hold = &b
	default:
		// The name is the sender's own text: quote it and keep it short.
		r := []rune(name)
		if len(r) > 64 {
			r = r[:64]
		}
		return fmt.Errorf("%w: unknown field %q", errBadFilter, string(r))
	}

	return nil
}

// readList reads v as a JSON array whose every element item accepts. An
// array with no elements is returned as an empty, non-nil slice, which
// Validate refuses.
func readList[T any](name string, v any, expected string, item func(any) (T, bool)) ([]T, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, fieldError(name, expected)
	}
	out := make([]T, 0, len(arr))
	for _, e := range arr {
		t, ok := item(e)
		if !ok {
			return nil, fieldError(name, expected)
		}
		out = append(out, t)
	}

	return out, nil
}

// readMCCEntry reads 5411 or [5811, 5814]. The order of a pair is checked
// by Validate.
func readMCCEntry(v any) (MCCRange, bool) {
	if pair, ok := v.([]any); ok {
		if len(pair) != 2 {
			return MCCRange{}, false
		}
		from, ok1 := smallInt(pair[0], maxMCC)
		to, ok2 := smallInt(pair[1], maxMCC)

		return MCCRange{From: mcc.Code(from), To: mcc.Code(to)}, ok1 && ok2
	}
	code, ok := smallInt(v, maxMCC)

	return MCCRange{From: mcc.Code(code), To: mcc.Code(code)}, ok
}

// MarshalJSON writes f in the protocol's form, leaving out the fields
// that are not set. It does not validate: a list set to no values is
// written as [], which a relay refuses rather than reads as "match all".
func (f Filter) MarshalJSON() ([]byte, error) {
	type wire struct {
		Accounts      []string        `json:"accounts,omitzero"`
		Direction     Direction       `json:"direction,omitzero"`
		MinAmount     *int64          `json:"minAmount,omitzero"`
		MaxAmount     *int64          `json:"maxAmount,omitzero"`
		CurrencyCodes []currency.Code `json:"currencyCodes,omitzero"`
		MCC           []mccEntry      `json:"mcc,omitzero"`
		Categories    []mcc.Category  `json:"categories,omitzero"`
		Hold          *bool           `json:"hold,omitzero"`
	}
	w := wire{
		Accounts:      f.Accounts,
		Direction:     f.Direction,
		MinAmount:     f.MinAmount,
		MaxAmount:     f.MaxAmount,
		CurrencyCodes: f.CurrencyCodes,
		Categories:    f.Categories,
		Hold:          f.Hold,
	}
	if f.MCC != nil {
		w.MCC = make([]mccEntry, len(f.MCC))
		for i, r := range f.MCC {
			w.MCC[i] = mccEntry(r)
		}
	}

	return json.Marshal(w)
}

// mccEntry writes an MCCRange as the protocol has it: a number for a
// single code, a pair for a range.
type mccEntry MCCRange

func (e mccEntry) MarshalJSON() ([]byte, error) {
	if e.From == e.To {
		return json.Marshal(e.From)
	}

	return json.Marshal([2]mcc.Code{e.From, e.To})
}

// LogValue implements [slog.LogValuer]: the fields that are set, with
// every account id masked.
func (f Filter) LogValue() slog.Value {
	var attrs []slog.Attr
	if f.Accounts != nil {
		masked := make([]string, len(f.Accounts))
		for i, a := range f.Accounts {
			masked[i] = redact.ID(a)
		}
		attrs = append(attrs, slog.Any("accounts", masked))
	}
	if f.Direction != "" {
		attrs = append(attrs, slog.String("direction", string(f.Direction)))
	}
	if f.MinAmount != nil {
		attrs = append(attrs, slog.Int64("minAmount", *f.MinAmount))
	}
	if f.MaxAmount != nil {
		attrs = append(attrs, slog.Int64("maxAmount", *f.MaxAmount))
	}
	if f.CurrencyCodes != nil {
		attrs = append(attrs, slog.Any("currencyCodes", f.CurrencyCodes))
	}
	if f.MCC != nil {
		attrs = append(attrs, slog.Any("mcc", f.MCC))
	}
	if f.Categories != nil {
		attrs = append(attrs, slog.Any("categories", f.Categories))
	}
	if f.Hold != nil {
		attrs = append(attrs, slog.Bool("hold", *f.Hold))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that [Filter.LogValue]
// gives slog.
func (f Filter) Format(s fmt.State, verb rune) { redact.Format(s, verb, f.LogValue()) }
