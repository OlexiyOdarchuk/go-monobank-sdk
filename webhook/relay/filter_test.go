package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
)

// The vectors in this file and in match_test.go are ported from
// monobank-rs (crates/monobank-personal/src/webhook/relay/tests.rs, PR #77),
// so both SDKs are held to the same filter.

func ptr[T any](v T) *T { return &v }

func parse(t *testing.T, s string) Filter {
	t.Helper()
	var f Filter
	if err := json.Unmarshal([]byte(s), &f); err != nil {
		t.Fatalf("Unmarshal(%s): %v", s, err)
	}

	return f
}

func TestJSONReadsEveryField(t *testing.T) {
	got := parse(t, `{"accounts":["a","j"],"direction":"credit","minAmount":10000,"maxAmount":5000000,
		"currencyCodes":[980],"mcc":[5411,[5811,5814]],"categories":["Groceries","Restaurants"],
		"hold":false}`)
	want := Filter{
		Accounts:      []string{"a", "j"},
		Direction:     Credit,
		MinAmount:     ptr[int64](10_000),
		MaxAmount:     ptr[int64](5_000_000),
		CurrencyCodes: []currency.Code{currency.UAH},
		MCC:           []MCCRange{{From: 5411, To: 5411}, {From: 5811, To: 5814}},
		Categories:    []mcc.Category{mcc.CategoryGroceries, mcc.CategoryRestaurants},
		Hold:          ptr(false),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want) // masked, but shows the shape
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	const wire = `{"accounts":["a","j"],"direction":"credit","minAmount":10000,"maxAmount":5000000,"currencyCodes":[980],"mcc":[5411,[5811,5814]],"categories":["Groceries","Restaurants"],"hold":false}`
	if string(b) != wire {
		t.Fatalf("Marshal = %s, want %s", b, wire)
	}
	b, err = json.Marshal(Filter{})
	if err != nil || string(b) != "{}" {
		t.Fatalf("Marshal(Filter{}) = %s, %v; want {}", b, err)
	}
	// A pointer marshals the same.
	b, err = json.Marshal(&want)
	if err != nil || string(b) != wire {
		t.Fatalf("Marshal(&f) = %s, %v", b, err)
	}
}

func TestBadFiltersAreRefused(t *testing.T) {
	bad := []string{
		`not json`,
		`[]`,
		`null`,
		`"credit"`,
		`{"directon":"credit"}`,
		`{"Direction":"credit"}`,
		`{"direction":null}`,
		`{"direction":"in"}`,
		`{"direction":"Credit"}`,
		`{"accounts":"acc"}`,
		`{"accounts":[1]}`,
		`{"minAmount":-1}`,
		`{"minAmount":10.0}`,
		`{"minAmount":1e3}`,
		`{"maxAmount":"100"}`,
		`{"currencyCodes":[1000]}`,
		`{"currencyCodes":980}`,
		`{"currencyCodes":["UAH"]}`,
		`{"mcc":[10000]}`,
		`{"mcc":[[5814,5811]]}`,
		`{"mcc":[[5811]]}`,
		`{"mcc":[[5811,5812,5813]]}`,
		`{"mcc":[[5811,10000]]}`,
		`{"categories":["Food"]}`,
		`{"hold":"false"}`,
		`{"hold":0}`,
		// Decided by the maintainer, 2026-12-17.
		`{"accounts":[]}`,
		`{"currencyCodes":[]}`,
		`{"mcc":[]}`,
		`{"categories":[]}`,
		`{"minAmount":101,"maxAmount":100}`,
		`{"minAmount":9223372036854775808}`,
		`{"maxAmount":18446744073709551615}`,
		`{"maxAmount":18446744073709551616}`,
		`{"hold":true,"hold":true}`,
		`{"hold":true,"hold":false}`,
		`{"mcc":[5411],"mcc":[[5811,5814]]}`,
		`{"mcc":[{"from":1,"from":2}]}`,
		`{"mcc":[[{"a":1,"a":1}, 5814]]}`,
		`{"MinAmount":1}`,
		`{"minAmount":100.0}`,
		`{"minAmount":1e2}`,
		`{"minAmount":-0}`,
		// What encoding/json would let through.
		`{"minamount":1}`,
		`{"HOLD":true}`,
		`{"accounts":null}`,
		`{"minAmount":null}`,
		`{"mcc":null}`,
		`{"hold":null}`,
		`{"categories":null}`,
		`{"currencyCodes":null}`,
		`{"accounts":["a",null]}`,
		`{"hold":true,"ho\u006cd":true}`,
		`{"minAmount":1,"\u006dinAmount":1}`,
		`{"currencyCodes":[980.0]}`,
		`{"currencyCodes":[-0]}`,
		`{"currencyCodes":[-1]}`,
		`{"mcc":[5411.0]}`,
		`{"mcc":[-0]}`,
		`{"mcc":[[5811,5814.0]]}`,
		`{"mcc":[[]]}`,
		`{"categories":["groceries"]}`,
		`{"categories":[" Groceries"]}`,
		`{"hold":true} {}`,
		`{"hold":true}x`,
		`{"hold":true`,
		`{"accounts":["` + "\xff" + `"]}`,
		// Lone UTF-16 surrogates: agreed with monobank-rs, 2026-12-17.
		`{"accounts":["\ud800"]}`,
		`{"accounts":["\uD800"]}`,
		`{"accounts":["\udc00"]}`,
		`{"accounts":["\udfff\ud800"]}`,
		`{"accounts":["\ud800x"]}`,
		`{"accounts":["\ud800\u0041"]}`,
		`{"accounts":["\ud800\ud800"]}`,
		`{"accounts":["\ud800\n"]}`,
		`{"accounts":["a\\\ud800"]}`,
		`{"\udbff":1}`,
		`{"x":"\ud800","hold":true}`,
		``,
		`   `,
		`{"x":1}`,
		strings.Repeat("[", 200) + strings.Repeat("]", 200),
		`{"mcc":` + strings.Repeat("[", 200) + strings.Repeat("]", 200) + `}`,
	}
	for _, s := range bad {
		before := Filter{Hold: ptr(true)}
		f := before
		err := json.Unmarshal([]byte(s), &f)
		if err == nil {
			t.Errorf("Unmarshal(%q) = nil, want an error", s)
			continue
		}
		if !reflect.DeepEqual(f, before) {
			t.Errorf("Unmarshal(%q) changed the filter on error", s)
		}
		// encoding/json reports its own syntax errors before calling
		// UnmarshalJSON; ours wrap errBadFilter.
		var syntax *json.SyntaxError
		if !errors.Is(err, errBadFilter) && !errors.As(err, &syntax) {
			t.Errorf("Unmarshal(%q) = %v, want errBadFilter", s, err)
		}
		if _, err := parseFilter([]byte(s)); !errors.Is(err, errBadFilter) {
			t.Errorf("parseFilter(%q) = %v, want errBadFilter", s, err)
		}
	}
}

func TestBadFilterMessages(t *testing.T) {
	// The message names the field, never a value.
	_, err := parseFilter([]byte(`{"accounts":"UA213223130000026007233566001"}`))
	if err == nil || !strings.Contains(err.Error(), "accounts") || strings.Contains(err.Error(), "UA21") {
		t.Errorf("err = %v; want the field named and the value left out", err)
	}
	// A repeat is named as such, nested ones too; broken JSON is not.
	for _, s := range []string{
		`{"hold":true,"hold":true}`,
		`{"mcc":[[5811,5814]],"x":{"y":1,"y":2}}`,
	} {
		_, err := parseFilter([]byte(s))
		if err == nil || !strings.Contains(err.Error(), "more than once") {
			t.Errorf("parseFilter(%s) = %v, want a repeated key", s, err)
		}
	}
	_, err = parseFilter([]byte(`{"hold":true`))
	if err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Errorf("err = %v, want not valid JSON", err)
	}
	// An unknown name is quoted and cut short.
	long := strings.Repeat("z", 200)
	_, err = parseFilter([]byte(`{"` + long + `":1}`))
	if err == nil || strings.Contains(err.Error(), strings.Repeat("z", 65)) ||
		!strings.Contains(err.Error(), strings.Repeat("z", 64)) {
		t.Errorf("err = %v, want the name cut to 64 characters", err)
	}
}

func TestAllowedEdges(t *testing.T) {
	for _, s := range []string{
		`{}`,
		` { } `,
		`{"minAmount":100,"maxAmount":100}`,
		`{"maxAmount":9223372036854775807}`,
		`{"minAmount":0}`,
		`{"mcc":[[5811,5811]]}`,
		`{"mcc":[0,9999,[0,9999]]}`,
		`{"currencyCodes":[0,999]}`,
		`{"accounts":["a","a"]}`,
		`{"\u0068old":true}`,
		`{"accounts":["\ud83d\ude00","\uD83D\uDE00","\uffff","\ud7ff","\ue000"]}`,
		`{"accounts":["\\ud800","\\\\ud800","\"\ud83d\ude00"]}`,
	} {
		if _, err := parseFilter([]byte(s)); err != nil {
			t.Errorf("parseFilter(%s) = %v, want nil", s, err)
		}
	}
}

func TestCategoryNamesAreThoseOfTheMCCTable(t *testing.T) {
	// Every category an MCC can have is a name the filter knows.
	for code := mcc.Code(0); code <= 9999; code++ {
		if c := code.Category(); !knownCategory(c) {
			t.Fatalf("mcc %d: category %q is not in knownCategories", code, c)
		}
	}
	if len(knownCategories) != 20 {
		t.Fatalf("%d categories, monobank-types has 20", len(knownCategories))
	}
	for _, c := range knownCategories {
		got := parse(t, fmt.Sprintf(`{"categories":[%q]}`, c))
		if !reflect.DeepEqual(got, Filter{Categories: []mcc.Category{c}}) {
			t.Errorf("category %q read as %v", c, got.Categories)
		}
	}
}

func TestValidateCodeBuiltFilters(t *testing.T) {
	bad := []Filter{
		{CurrencyCodes: []currency.Code{1000}},
		{CurrencyCodes: []currency.Code{-1}},
		{MCC: []MCCRange{{From: 10_000, To: 10_000}}},
		{MCC: []MCCRange{{From: -1, To: 5}}},
		{MCC: []MCCRange{{From: 5814, To: 5811}}},
		{MCC: []MCCRange{{From: 5411}}}, // To left out by mistake
		{Accounts: []string{}},
		{CurrencyCodes: []currency.Code{}},
		{MCC: []MCCRange{}},
		{Categories: []mcc.Category{}},
		{Categories: []mcc.Category{"Food"}},
		{Direction: "Credit"},
		{MinAmount: ptr[int64](101), MaxAmount: ptr[int64](100)},
		{MinAmount: ptr[int64](-1)},
		{MaxAmount: ptr[int64](-1)},
	}
	for _, f := range bad {
		if err := f.Validate(); !errors.Is(err, errBadFilter) {
			t.Errorf("Validate(%+v) = %v, want errBadFilter", f, err)
		}
	}
	good := []Filter{
		{},
		{MCC: []MCCRange{{From: 5811, To: 5814}}},
		{MinAmount: ptr[int64](100), MaxAmount: ptr[int64](1<<63 - 1)},
		{Direction: Debit, Hold: ptr(false)},
	}
	for _, f := range good {
		if err := f.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", f, err)
		}
	}
}

func TestEmptyListsMarshalAsEmptyLists(t *testing.T) {
	// A list set to no values must reach a relay as [] (refused there),
	// never be dropped and read as "match all".
	b, err := json.Marshal(Filter{Accounts: []string{}, MCC: []MCCRange{}})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"accounts":[],"mcc":[]}` {
		t.Fatalf("Marshal = %s", b)
	}
}

func TestLogValueAndFormatHideAccounts(t *testing.T) {
	f := Filter{
		Accounts:  []string{"UA213223130000026007233566001", "jarIdSecret"},
		Direction: Credit,
		MinAmount: ptr[int64](100),
		Hold:      ptr(true),
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(verb, f)
		if strings.Contains(out, "UA21") || strings.Contains(out, "jarIdSecret") {
			t.Errorf("%s shows an account id: %s", verb, out)
		}
		if !strings.Contains(out, "credit") || !strings.Contains(out, "100") {
			t.Errorf("%s hides too much: %s", verb, out)
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "filter", f)
	if strings.Contains(buf.String(), "UA21") || strings.Contains(buf.String(), "jarIdSecret") {
		t.Errorf("slog shows an account id: %s", buf.String())
	}
}

// FuzzFilterJSON checks that whatever UnmarshalJSON accepts is valid and
// survives a round trip through MarshalJSON.
func FuzzFilterJSON(f *testing.F) {
	for _, s := range []string{
		`{}`, `{"accounts":["a"],"direction":"debit","minAmount":1,"maxAmount":2}`,
		`{"currencyCodes":[980,840],"mcc":[5411,[5811,5814]],"categories":["Fuel"],"hold":true}`,
		`{"hold":true,"hold":true}`, `{"minAmount":-0}`, `{"accounts":[]}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := parseFilter(data)
		if err != nil {
			return
		}
		if err := got.Validate(); err != nil {
			t.Fatalf("accepted %q but Validate = %v", data, err)
		}
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		again, err := parseFilter(b)
		if err != nil || !reflect.DeepEqual(again, got) {
			t.Fatalf("round trip of %q: %s, %v", data, b, err)
		}
	})
}

func TestSurrogatePairsDecode(t *testing.T) {
	f := parse(t, `{"accounts":["\ud83d\ude00","\\ud800"]}`)
	if want := []string{"\U0001F600", `\ud800`}; !reflect.DeepEqual(f.Accounts, want) {
		t.Fatalf("accounts = %q, want %q", f.Accounts, want)
	}
}
