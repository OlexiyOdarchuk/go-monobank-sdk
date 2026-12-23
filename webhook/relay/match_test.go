package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
)

// eventWith is a StatementItem body with the fields filters read, the
// same as event_with in monobank-rs.
func eventWith(account string, amount int64, currencyCode, code int, hold bool) []byte {
	return fmt.Appendf(nil, `{"type":"StatementItem","data":{"account":%q,"statementItem":{"id":"t","time":1554466347,"description":"","mcc":%d,"originalMcc":%d,"hold":%t,"amount":%d,"operationAmount":%d,"currencyCode":%d,"commissionRate":0,"cashbackAmount":0,"balance":0}}}`,
		account, code, code, hold, amount, amount, currencyCode)
}

var unknownEvent = []byte(`{"type":"AccountUpdate","data":{"x":1}}`)

func TestEachFieldMatchesAsTheProtocolSays(t *testing.T) {
	e := eventWith("acc", -95_000, 980, 5411, true)
	yes := []Filter{
		{},
		{Accounts: []string{"other", "acc"}},
		{Direction: Debit},
		{MinAmount: ptr[int64](95_000), MaxAmount: ptr[int64](95_000)},
		{CurrencyCodes: []currency.Code{currency.UAH}},
		{MCC: []MCCRange{{From: 5411, To: 5411}}},
		{MCC: []MCCRange{{From: 5400, To: 5499}}},
		{Categories: []mcc.Category{mcc.CategoryGroceries}},
		{Hold: ptr(true)},
	}
	for _, f := range yes {
		if !f.matchBody(e) {
			t.Errorf("%+v does not match, want a match", f)
		}
	}
	no := []Filter{
		{Accounts: []string{"other"}},
		{Direction: Credit},
		{MinAmount: ptr[int64](95_001)},
		{MaxAmount: ptr[int64](94_999)},
		{CurrencyCodes: []currency.Code{currency.USD}},
		{MCC: []MCCRange{{From: 5412, To: 5412}}},
		{MCC: []MCCRange{{From: 5412, To: 5499}}},
		{Categories: []mcc.Category{mcc.CategoryRetail}},
		{Hold: ptr(false)},
		// Different fields must all match.
		{Direction: Debit, Hold: ptr(false)},
	}
	for _, f := range no {
		if f.matchBody(e) {
			t.Errorf("%+v matches, want no match", f)
		}
	}
}

func TestInvalidFiltersMatchNothing(t *testing.T) {
	// A filter built in code that skipped Validate must not widen what a
	// target gets.
	debit := eventWith("acc", -5, 980, 5411, false)
	credit := eventWith("acc", 5, 980, 5411, false)
	invalid := []Filter{
		{Direction: "Credit"},
		{Direction: "debit "},
		{MaxAmount: ptr[int64](-1)},
		{MinAmount: ptr[int64](-1)},
		{MinAmount: ptr[int64](10), MaxAmount: ptr[int64](1)},
		{Accounts: []string{}},
		{CurrencyCodes: []currency.Code{}},
		{CurrencyCodes: []currency.Code{980, 1000}},
		{MCC: []MCCRange{}},
		{MCC: []MCCRange{{From: 5411}}},
		{MCC: []MCCRange{{From: 0, To: 10_000}}},
		{Categories: []mcc.Category{}},
		{Categories: []mcc.Category{"groceries"}},
	}
	for _, f := range invalid {
		for _, body := range [][]byte{debit, credit, unknownEvent} {
			if f.matchBody(body) {
				t.Errorf("invalid %+v matches %s", f, body)
			}
		}
		if err := checkScope(&f, &Filter{}); !errors.Is(err, errBadFilter) {
			t.Errorf("checkScope(%+v, {}) = %v, want errBadFilter", f, err)
		}
		if err := checkScope(&Filter{}, &f); !errors.Is(err, errBadFilter) {
			t.Errorf("checkScope({}, %+v) = %v, want errBadFilter", f, err)
		}
	}
}

func TestAmountOfMinInt64IsTwoToThe63(t *testing.T) {
	e := eventWith("acc", math.MinInt64, 980, 5411, false)
	if !(&Filter{MinAmount: ptr[int64](math.MaxInt64)}).matchBody(e) {
		t.Error("|MinInt64| is below MaxInt64")
	}
	if (&Filter{MaxAmount: ptr[int64](math.MaxInt64)}).matchBody(e) {
		t.Error("|MinInt64| is not above MaxInt64")
	}
	if !(&Filter{Direction: Debit}).matchBody(e) {
		t.Error("MinInt64 is not a debit")
	}
}

func TestAmountOfZeroHasNoDirection(t *testing.T) {
	zero := eventWith("acc", 0, 980, 5411, false)
	if (&Filter{Direction: Credit}).matchBody(zero) || (&Filter{Direction: Debit}).matchBody(zero) {
		t.Error("an amount of 0 has a direction")
	}
	if !(&Filter{MaxAmount: ptr[int64](0)}).matchBody(zero) {
		t.Error("maxAmount 0 does not match an amount of 0")
	}
}

func TestCurrencyIsTheOneOnTheItemAndMCCNotTheOriginal(t *testing.T) {
	body := []byte(`{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"t","time":1,"mcc":5411,"originalMcc":5812,"hold":false,"amount":-1,"operationAmount":-3,"currencyCode":840,"commissionRate":0,"cashbackAmount":0,"balance":0}}}`)
	cases := []struct {
		f    Filter
		want bool
	}{
		{Filter{CurrencyCodes: []currency.Code{currency.USD}}, true},
		{Filter{MCC: []MCCRange{{From: 5411, To: 5411}}}, true},
		{Filter{MCC: []MCCRange{{From: 5812, To: 5812}}}, false},
		{Filter{Categories: []mcc.Category{mcc.CategoryRestaurants}}, false},
	}
	for _, c := range cases {
		if got := c.f.matchBody(body); got != c.want {
			t.Errorf("%+v: match = %t, want %t", c.f, got, c.want)
		}
	}
}

// The codes below changed category when the MCC table was filled in (issue
// #261): before, 7210 was Hotels and the others Unknown. The filter takes the
// category from mcc.Code.Category, so it follows the table, and monobank-rs
// reads the same table.
func TestCategoryFilterFollowsTheMCCTable(t *testing.T) {
	cases := []struct {
		code       int
		in, notIn  mcc.Category
		descriptor string
	}{
		{7210, mcc.CategoryContracted, mcc.CategoryHotels, "laundry"},
		{7311, mcc.CategoryProfessional, mcc.CategoryUnknown, "advertising"},
		{7523, mcc.CategoryTransport, mcc.CategoryUnknown, "parking"},
		{7622, mcc.CategoryContracted, mcc.CategoryUnknown, "electronics repair"},
		{8111, mcc.CategoryProfessional, mcc.CategoryUnknown, "legal services"},
		// Hotels end where the personal services start; the empty blocks stay empty.
		{7209, mcc.CategoryHotels, mcc.CategoryContracted, "last lodging code"},
		{7450, mcc.CategoryUnknown, mcc.CategoryTransport, "unassigned"},
	}
	for _, c := range cases {
		e := eventWith("acc", -100, 980, c.code, false)
		if !(&Filter{Categories: []mcc.Category{c.in}}).matchBody(e) {
			t.Errorf("mcc %d (%s) does not match %s", c.code, c.descriptor, c.in)
		}
		if (&Filter{Categories: []mcc.Category{c.notIn}}).matchBody(e) {
			t.Errorf("mcc %d (%s) matches %s", c.code, c.descriptor, c.notIn)
		}
	}
}

// The CHANGELOG tells those who relied on the old Hotels (3500-3999 and
// 7000-7299) to list the codes in MCC instead of Categories. The fields of a
// filter all have to match, so a category next to a range of codes outside it
// is a filter that passes nothing, and still passes Validate.
func TestOldHotelsAsMCCRangesInsteadOfCategories(t *testing.T) {
	oldHotels := Filter{MCC: []MCCRange{{From: 3500, To: 3999}, {From: 7000, To: 7299}}}
	if err := oldHotels.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	for _, code := range []int{3500, 3700, 7000, 7011, 7209, 7210, 7299} {
		if !oldHotels.matchBody(eventWith("acc", -100, 980, code, false)) {
			t.Errorf("mcc %d does not match the old Hotels as ranges", code)
		}
	}
	for _, code := range []int{3499, 4000, 5411, 7300, 7523} {
		if oldHotels.matchBody(eventWith("acc", -100, 980, code, false)) {
			t.Errorf("mcc %d matches the old Hotels as ranges", code)
		}
	}

	both := Filter{Categories: []mcc.Category{mcc.CategoryHotels}, MCC: []MCCRange{{From: 7210, To: 7299}}}
	if err := both.Validate(); err != nil {
		t.Fatalf("Validate() = %v, the filter is valid and passes nothing", err)
	}
	for _, code := range []int{7011, 7210} {
		if both.matchBody(eventWith("acc", -100, 980, code, false)) {
			t.Errorf("mcc %d matches a category together with a range outside it", code)
		}
	}
}

func TestOtherEventTypesMatchOnlyTheEmptyFilter(t *testing.T) {
	empty := parse(t, `{}`)
	if !(&Filter{}).matchBody(unknownEvent) || !empty.matchBody(unknownEvent) {
		t.Error("the empty filter does not match another event type")
	}
	for _, f := range []Filter{{Hold: ptr(false)}, {Accounts: []string{"acc"}}} {
		if f.matchBody(unknownEvent) {
			t.Errorf("%+v matches another event type", f)
		}
	}
	// The type is compared exactly.
	lower := []byte(`{"type":"statementItem","data":{"account":"acc"}}`)
	if (&Filter{Accounts: []string{"acc"}}).matchBody(lower) {
		t.Error(`"statementItem" read as "StatementItem"`)
	}
}

func TestEventWithoutTheFieldDoesNotMatch(t *testing.T) {
	// Each body lacks the field, or has it in a form monobank-rs does not
	// read (wrong type, null, a float, -0, out of range, another case).
	cases := []struct {
		name string
		f    Filter
		body string
	}{
		{"no account", Filter{Accounts: []string{""}},
			`{"type":"StatementItem","data":{"statementItem":{"amount":-1}}}`},
		{"account null", Filter{Accounts: []string{"acc"}},
			`{"type":"StatementItem","data":{"account":null,"statementItem":{}}}`},
		{"account in another case", Filter{Accounts: []string{"acc"}},
			`{"type":"StatementItem","data":{"Account":"acc","statementItem":{}}}`},
		{"no amount, direction", Filter{Direction: Debit},
			`{"type":"StatementItem","data":{"account":"acc","statementItem":{}}}`},
		{"no amount, maxAmount", Filter{MaxAmount: ptr[int64](math.MaxInt64)},
			`{"type":"StatementItem","data":{"account":"acc","statementItem":{}}}`},
		{"no amount, minAmount 0", Filter{MinAmount: ptr[int64](0)},
			`{"type":"StatementItem","data":{"account":"acc","statementItem":{}}}`},
		{"amount a float", Filter{Direction: Debit},
			`{"type":"StatementItem","data":{"statementItem":{"amount":-100.0}}}`},
		{"amount an exponent", Filter{Direction: Debit},
			`{"type":"StatementItem","data":{"statementItem":{"amount":-1e2}}}`},
		{"amount -0", Filter{MaxAmount: ptr[int64](0)},
			`{"type":"StatementItem","data":{"statementItem":{"amount":-0}}}`},
		{"amount a string", Filter{Direction: Debit},
			`{"type":"StatementItem","data":{"statementItem":{"amount":"-100"}}}`},
		{"amount beyond int64", Filter{Direction: Credit},
			`{"type":"StatementItem","data":{"statementItem":{"amount":9223372036854775808}}}`},
		{"no currencyCode", Filter{CurrencyCodes: []currency.Code{0}},
			`{"type":"StatementItem","data":{"statementItem":{"amount":1}}}`},
		{"currencyCode as text", Filter{CurrencyCodes: []currency.Code{980}},
			`{"type":"StatementItem","data":{"statementItem":{"currencyCode":"980"}}}`},
		{"no mcc", Filter{MCC: []MCCRange{{From: 0, To: 9999}}},
			`{"type":"StatementItem","data":{"statementItem":{"originalMcc":5411}}}`},
		{"no mcc, categories", Filter{Categories: []mcc.Category{mcc.CategoryUnknown}},
			`{"type":"StatementItem","data":{"statementItem":{"originalMcc":5411}}}`},
		{"mcc negative", Filter{Categories: []mcc.Category{mcc.CategoryUnknown}},
			`{"type":"StatementItem","data":{"statementItem":{"mcc":-1}}}`},
		{"mcc beyond 16 bits", Filter{Categories: []mcc.Category{mcc.CategoryUnknown}},
			`{"type":"StatementItem","data":{"statementItem":{"mcc":65536}}}`},
		{"no hold", Filter{Hold: ptr(false)},
			`{"type":"StatementItem","data":{"account":"acc","statementItem":{"amount":-1}}}`},
		{"hold null", Filter{Hold: ptr(false)},
			`{"type":"StatementItem","data":{"statementItem":{"hold":null}}}`},
		{"hold a string", Filter{Hold: ptr(false)},
			`{"type":"StatementItem","data":{"statementItem":{"hold":"false"}}}`},
		{"no statementItem", Filter{Hold: ptr(false)},
			`{"type":"StatementItem","data":{"account":"acc"}}`},
		{"no data", Filter{Accounts: []string{"acc"}},
			`{"type":"StatementItem"}`},
		{"data not an object", Filter{Accounts: []string{"acc"}},
			`{"type":"StatementItem","data":["acc"]}`},
	}
	for _, c := range cases {
		if c.f.matchBody([]byte(c.body)) {
			t.Errorf("%s: %+v matches", c.name, c.f)
		}
	}
	// The empty filter still takes these events: the bank's body is
	// forwarded as it is, and the filter has nothing to test.
	if !(&Filter{}).matchBody([]byte(`{"type":"StatementItem","data":{}}`)) {
		t.Error("the empty filter refuses a StatementItem without fields")
	}
	// mcc 10000 to 65535 is a code monobank-rs reads; its category is Unknown.
	big := []byte(`{"type":"StatementItem","data":{"statementItem":{"mcc":65535}}}`)
	if !(&Filter{Categories: []mcc.Category{mcc.CategoryUnknown}}).matchBody(big) {
		t.Error("mcc 65535 is not in the Unknown category")
	}
}

// A body with no readable type is an event of no type: as in
// monobank-rs, it passes the empty filter and no other.
func TestBodiesWithoutATypePassOnlyTheEmptyFilter(t *testing.T) {
	for _, body := range []string{
		``,
		`not json`,
		`[]`,
		`null`,
		`{}`,
		`{"data":{}}`,
		`{"type":1}`,
		`{"type":null}`,
		`{"type":"statementitem"}`,
		`{"type":"StatementItem","type":"StatementItem","data":{"account":"acc"}}`,
		`{"type":"StatementItem","data":{}} {}`,
	} {
		if !(&Filter{}).matchBody([]byte(body)) {
			t.Errorf("the empty filter refuses %q", body)
		}
		if (&Filter{Accounts: []string{"acc"}}).matchBody([]byte(body)) {
			t.Errorf("an accounts filter matches %q", body)
		}
		if (&Filter{Hold: ptr(false)}).matchBody([]byte(body)) {
			t.Errorf("a hold filter matches %q", body)
		}
	}
}

// A key repeated in its object, of another JSON type or out of range is
// missing: it fails the filters that test it, and only those, as in
// monobank-rs.
func TestUnreadableKeyFailsOnlyItsOwnFilters(t *testing.T) {
	type check struct {
		f    Filter
		want bool
	}
	accounts := Filter{Accounts: []string{"acc"}}
	debit := Filter{Direction: Debit}
	minimum := Filter{MinAmount: ptr[int64](1)}
	uah := Filter{CurrencyCodes: []currency.Code{currency.UAH}}
	grocery := Filter{MCC: []MCCRange{{From: 5411, To: 5411}}}
	groceries := Filter{Categories: []mcc.Category{mcc.CategoryGroceries}}
	held := Filter{Hold: ptr(false)}
	item := func(fields string) string {
		return `{"type":"StatementItem","data":{"account":"acc","statementItem":{` + fields + `}}}`
	}
	all := `"amount":-5,"currencyCode":980,"mcc":5411,"hold":false`
	for _, c := range []struct {
		body   string
		checks []check
	}{
		{item(`"amount":-5,"amo\u0075nt":-1,"currencyCode":980,"mcc":5411,"hold":false`),
			[]check{{debit, false}, {minimum, false}, {accounts, true}, {uah, true}, {grocery, true}, {held, true}}},
		{item(`"amount":-5,"currencyCode":980,"mcc":5411,"hold":true,"hold":false`),
			[]check{{held, false}, {Filter{Hold: ptr(true)}, false}, {debit, true}, {grocery, true}}},
		{item(`"amount":-5,"currencyCode":980,"mcc":5411,"mcc":5411,"hold":false`),
			[]check{{grocery, false}, {groceries, false}, {debit, true}, {uah, true}, {held, true}}},
		{`{"type":"StatementItem","data":{"account":"acc","account":"acc","statementItem":{` + all + `}}}`,
			[]check{{accounts, false}, {debit, true}, {held, true}, {Filter{}, true}}},
		{`{"type":"StatementItem","data":{"account":"acc","statementItem":{` + all + `},"statementItem":{` + all + `}}}`,
			[]check{{accounts, true}, {debit, false}, {uah, false}, {grocery, false}, {held, false}}},
		{`{"type":"StatementItem","data":{"account":"acc","statementItem":{` + all + `}},"data":{}}`,
			[]check{{accounts, false}, {debit, false}, {Filter{}, true}}},
		// Of another JSON type or not an integer: missing, not refused.
		{item(`"amount":-5.5,"currencyCode":"980","mcc":null,"hold":"false"`),
			[]check{{accounts, true}, {debit, false}, {minimum, false}, {uah, false}, {grocery, false}, {held, false}}},
		{item(`"amount":-0,"currencyCode":980,"mcc":5411,"hold":false`), []check{{debit, false}, {accounts, true}}},
		{item(`"amount":1e2,"currencyCode":980,"mcc":5411,"hold":false`), []check{{minimum, false}, {uah, true}}},
		{item(`"amount":100.0,"currencyCode":980,"mcc":5411,"hold":false`), []check{{minimum, false}, {uah, true}}},
		{item(`"amount":-9223372036854775809,"currencyCode":980`), []check{{debit, false}, {uah, true}}},
		{item(`"amount":-5,"currencyCode":65536,"mcc":-1`), []check{{debit, true}, {uah, false}, {grocery, false}}},
		{`{"type":"StatementItem","data":"acc"}`, []check{{Filter{}, true}, {accounts, false}, {debit, false}}},
		{`{"type":"StatementItem","data":{"account":1,"statementItem":[]}}`,
			[]check{{Filter{}, true}, {accounts, false}, {held, false}}},
		// Not valid Unicode: missing, the rest still read.
		{`{"type":"StatementItem","data":{"account":"` + "\xff" + `","statementItem":{"amount":-5}}}`,
			[]check{{accounts, false}, {debit, true}, {Filter{}, true}}},
		{`{"type":"StatementItem","data":{"account":"\ud800","statementItem":{"amount":-5}}}`,
			[]check{{accounts, false}, {debit, true}}},
		// A number nothing can hold: only its own key is missing.
		{item(`"amount":1e400,"currencyCode":980,"mcc":5411,"hold":false`), []check{{debit, false}, {uah, true}, {held, true}}},
		{item(`"amount":-` + strings.Repeat("9", 400) + `,"currencyCode":980`), []check{{minimum, false}, {uah, true}}},
		{item(`"amount":-5,"currencyCode":1e400,"mcc":` + strings.Repeat("1", 400)), []check{{debit, true}, {uah, false}, {grocery, false}}},
		// A key the filter does not read may repeat.
		{`{"type":"StatementItem","x":1,"x":2,"data":{"account":"acc","statementItem":{"amount":-5,"comment":1,"comment":2}}}`,
			[]check{{Filter{Accounts: []string{"acc"}, Direction: Debit}, true}}},
	} {
		for _, ch := range c.checks {
			if got := ch.f.matchBody([]byte(c.body)); got != ch.want {
				t.Errorf("%v on %s: match = %t, want %t", ch.f, c.body, got, ch.want)
			}
		}
	}
}

func TestScopeAndFilterBothApply(t *testing.T) {
	scope := Filter{Accounts: []string{"jar"}, Direction: Credit}
	target := Filter{MinAmount: ptr[int64](10_000)}
	if err := checkScope(&scope, &target); err != nil {
		t.Fatalf("checkScope = %v", err)
	}
	cases := []struct {
		body []byte
		want bool
	}{
		{eventWith("jar", 20_000, 980, 4829, false), true},
		{eventWith("jar", 5_000, 980, 4829, false), false},   // below the target's filter
		{eventWith("card", 20_000, 980, 4829, false), false}, // outside the scope
		{eventWith("jar", -20_000, 980, 4829, false), false}, // outside the scope
		{unknownEvent, false},                                // the scope is not empty
	}
	for i, c := range cases {
		e := readEvent(c.body)
		if got := scope.matches(&e) && target.matches(&e); got != c.want {
			t.Errorf("case %d: match = %t, want %t", i, got, c.want)
		}
	}
	// Both empty: every event type.
	e := readEvent(unknownEvent)
	if !(&Filter{}).matches(&e) {
		t.Error("empty scope and filter refuse another event type")
	}
	// A filter the scope rules out is refused.
	if err := checkScope(&scope, &Filter{Direction: Debit}); !errors.Is(err, errOutOfScope) {
		t.Errorf("checkScope = %v, want errOutOfScope", err)
	}
}

func TestDisjointFiltersByField(t *testing.T) {
	cases := []struct {
		a, b     Filter
		disjoint bool
	}{
		{Filter{Accounts: []string{"a"}}, Filter{Accounts: []string{"b"}}, true},
		{Filter{Accounts: []string{"a", "b"}}, Filter{Accounts: []string{"b"}}, false},
		{Filter{Direction: Credit}, Filter{Direction: Debit}, true},
		{Filter{MinAmount: ptr[int64](100)}, Filter{MaxAmount: ptr[int64](99)}, true},
		{Filter{MinAmount: ptr[int64](100)}, Filter{MaxAmount: ptr[int64](100)}, false},
		{Filter{CurrencyCodes: []currency.Code{currency.UAH}}, Filter{CurrencyCodes: []currency.Code{currency.USD}}, true},
		{Filter{MCC: []MCCRange{{From: 5811, To: 5814}}}, Filter{MCC: []MCCRange{{From: 5814, To: 5814}}}, false},
		{Filter{MCC: []MCCRange{{From: 5811, To: 5814}}}, Filter{MCC: []MCCRange{{From: 5815, To: 5815}}}, true},
		{Filter{Categories: []mcc.Category{mcc.CategoryFuel}}, Filter{Categories: []mcc.Category{mcc.CategoryHealth}}, true},
		{Filter{Hold: ptr(true)}, Filter{Hold: ptr(false)}, true},
		{Filter{Hold: ptr(true)}, Filter{}, false},
		{Filter{}, Filter{}, false},
	}
	for _, c := range cases {
		if got := disjoint(&c.a, &c.b); got != c.disjoint {
			t.Errorf("disjoint(%+v, %+v) = %t, want %t", c.a, c.b, got, c.disjoint)
		}
		if got := disjoint(&c.b, &c.a); got != c.disjoint {
			t.Errorf("disjoint(%+v, %+v) = %t, want %t", c.b, c.a, got, c.disjoint)
		}
	}
}

// randomFilter and randomEvent draw from the same small domains as
// any_filter and any_event in monobank-rs, so the properties below meet
// each case often.
func randomFilter(r *rand.Rand) Filter {
	var f Filter
	pick := func() bool { return r.IntN(2) == 0 }
	if pick() {
		f.Accounts = randomList(r, []string{"a", "b", "c"})
	}
	if pick() {
		f.Direction = []Direction{Credit, Debit}[r.IntN(2)]
	}
	lo, hi := int64(r.IntN(2000)), int64(r.IntN(2000))
	hasLo, hasHi := pick(), pick()
	if hasLo && hasHi && lo > hi {
		lo, hi = hi, lo
	}
	if hasLo {
		f.MinAmount = &lo
	}
	if hasHi {
		f.MaxAmount = &hi
	}
	if pick() {
		f.CurrencyCodes = randomList(r, []currency.Code{980, 840, 978})
	}
	if pick() {
		for range 1 + r.IntN(2) {
			from := mcc.Code(5400 + r.IntN(20))
			to := from
			if pick() {
				to += mcc.Code(r.IntN(5))
			}
			f.MCC = append(f.MCC, MCCRange{From: from, To: to})
		}
	}
	if pick() {
		f.Categories = randomList(r, knownCategories)
	}
	if pick() {
		f.Hold = ptr(pick())
	}

	return f
}

func randomList[T any](r *rand.Rand, from []T) []T {
	out := make([]T, 1+r.IntN(2))
	for i := range out {
		out[i] = from[r.IntN(len(from))]
	}

	return out
}

func randomEvent(r *rand.Rand) []byte {
	return eventWith(
		[]string{"a", "b", "c"}[r.IntN(3)],
		int64(r.IntN(5000))-2500,
		[]int{980, 840, 978}[r.IntN(3)],
		5395+r.IntN(35),
		r.IntN(2) == 0,
	)
}

const propertyRuns = 3000

// eventPool reads n random events once, so the properties below spend
// their time matching, not parsing (they run under -race -count=10 in CI).
func eventPool(t *testing.T, r *rand.Rand, n int) []event {
	t.Helper()
	pool := make([]event, n)
	for i := range pool {
		body := randomEvent(r)
		pool[i] = readEvent(body)
	}

	return pool
}

func TestPropertyJSONRoundTrips(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range propertyRuns {
		f := randomFilter(r)
		if err := f.Validate(); err != nil {
			t.Fatalf("generated %+v: %v", f, err)
		}
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		got, err := parseFilter(b)
		if err != nil || !reflect.DeepEqual(got, f) {
			t.Fatalf("%s read back as %+v, %v", b, got, err)
		}
	}
}

func TestPropertyDisjointFiltersNeverBothMatch(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	pool := eventPool(t, r, 500)
	seen := 0
	for range propertyRuns {
		a, b := randomFilter(r), randomFilter(r)
		if !disjoint(&a, &b) {
			continue
		}
		seen++
		for i := range pool {
			if a.matches(&pool[i]) && b.matches(&pool[i]) {
				t.Fatalf("disjoint %+v and %+v both match %+v", a, b, pool[i])
			}
		}
	}
	if seen < propertyRuns/10 {
		t.Fatalf("only %d disjoint pairs drawn", seen)
	}
}

func TestPropertyAmountsAreInclusiveBoundsOfTheAbsoluteAmount(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for range propertyRuns / 10 {
		lo, hi := int64(r.IntN(3000)), int64(r.IntN(3000))
		if lo > hi {
			lo, hi = hi, lo
		}
		amount := int64(r.IntN(5000)) - 2500
		abs := max(amount, -amount)
		f := Filter{MinAmount: &lo, MaxAmount: &hi}
		want := lo <= abs && abs <= hi
		if got := f.matchBody(eventWith("a", amount, 980, 5411, false)); got != want {
			t.Fatalf("[%d, %d] on %d: %t, want %t", lo, hi, amount, got, want)
		}
	}
}

func TestPropertyFieldsCombineWithAnd(t *testing.T) {
	// A filter matches exactly when each of its fields alone does.
	r := rand.New(rand.NewPCG(7, 8))
	pool := eventPool(t, r, 500)
	for range propertyRuns {
		f := randomFilter(r)
		e := &pool[r.IntN(len(pool))]
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := readJSON(b)
		if err != nil {
			t.Fatal(err)
		}
		each := true
		for _, m := range tree.(jsonObject) {
			one, err := json.Marshal(map[string]any{m.key: jsonValue(m.value)})
			if err != nil {
				t.Fatal(err)
			}
			g, err := parseFilter(one)
			if err != nil {
				t.Fatalf("%s: %v", one, err)
			}
			each = each && g.matches(e)
		}
		if got := f.matches(e); got != each {
			t.Fatalf("%s on %+v: %t, each field alone: %t", b, *e, got, each)
		}
	}
}

// jsonValue turns a tree value back into something encoding/json writes.
func jsonValue(v any) any {
	switch v := v.(type) {
	case jsonObject:
		m := make(map[string]any, len(v))
		for _, e := range v {
			m[e.key] = jsonValue(e.value)
		}
		return m
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = jsonValue(e)
		}
		return out
	default:
		return v
	}
}

func TestPropertyUnknownFieldsAreRefused(t *testing.T) {
	known := map[string]bool{
		"accounts": true, "direction": true, "minAmount": true, "maxAmount": true,
		"currencyCodes": true, "mcc": true, "categories": true, "hold": true,
	}
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	r := rand.New(rand.NewPCG(9, 10))
	for range propertyRuns {
		name := make([]byte, 1+r.IntN(12))
		for i := range name {
			name[i] = letters[r.IntN(len(letters))]
		}
		if known[string(name)] {
			continue
		}
		if _, err := parseFilter(fmt.Appendf(nil, `{%q:true}`, name)); !errors.Is(err, errBadFilter) {
			t.Fatalf("field %q: %v", name, err)
		}
	}
	// Each known name in another case is unknown too.
	for name := range known {
		for _, other := range []string{upperFirst(name), lowerAll(name)} {
			if other == name {
				continue
			}
			if _, err := parseFilter(fmt.Appendf(nil, `{%q:true}`, other)); !errors.Is(err, errBadFilter) {
				t.Errorf("field %q: %v", other, err)
			}
		}
	}
}

func upperFirst(s string) string { return string(s[0]-'a'+'A') + s[1:] }

func lowerAll(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c - 'A' + 'a'
		}
	}
	return string(b)
}
