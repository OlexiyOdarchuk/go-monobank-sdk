package undoc_test

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

type ownDecoder struct {
	Hidden string `json:"hidden"`
	Plain  string `json:"Plain"`
}

func (o *ownDecoder) UnmarshalJSON([]byte) error { return nil }

type textValue struct{ v string }

func (t *textValue) UnmarshalText(b []byte) error {
	t.v = string(b)

	return nil
}

type Embedded struct {
	Promoted string `json:"promoted"`
}

type tree struct {
	Name     string            `json:"name"`
	Children []*tree           `json:"children"`
	Embedded                   // promoted, as encoding/json does
	Skipped  string            `json:"-"`
	Untagged string            //nolint:tagliatelle // left out: not a tag
	hidden   string            //nolint:unused // unexported: left out
	Opaque   json.RawMessage   `json:"opaque"`
	Any      any               `json:"any"`
	Own      ownDecoder        `json:"own"`
	Text     textValue         `json:"text"`
	Bytes    []byte            `json:"bytes"`
	Dict     map[string]*tree  `json:"dict"`
	Ptr      *paymInfo         `json:"ptr"`
	Grid     [2][]int          `json:"grid"`
	Kind     accountType       `json:"kind"`
	Counts   map[string]int    `json:"counts"`
	Labels   map[string]string `json:"labels"`
}

func TestShape(t *testing.T) {
	r := registry()
	typ := reflect.TypeFor[tree]()
	for body, want := range map[string]string{
		// Model order, the SDK's spelling, other keys merged into "?" last.
		`{"KIND":"x","name":"a","zz":1,"Name":"b","yy":"s","promoted":true}`://
		`{"name":"string","promoted":"boolean","kind":"string","?":"integer|string"}`,
		// Arrays merge their elements; recursion follows the model.
		`{"children":[{"name":"a","q":1},{"children":[],"name":null}]}`: `{"children":[{"name":"null|string","children":[],"?":"integer"}]}`,
		// Map keys, opaque and own-decoder values: every key below is "?".
		`{"dict":{"k1":{"name":"a"},"k2":{"name":1}},"opaque":{"a":{"b":1}},"any":{"c":[1.5]},"own":{"hidden":"x"}}`: //
		`{"opaque":{"?":{"?":"integer"}},"any":{"?":["number"]},"own":{"?":"string"},` +
			`"dict":{"?":{"name":"integer|string"}}}`,
		// Text values, bytes, pointers, nested arrays.
		`{"text":"t","bytes":"AAE=","ptr":{"reference":"r"},"grid":[[1],[2.5]]}`://
		`{"text":"string","bytes":"string","ptr":{"reference":"string"},"grid":[["integer|number"]]}`,
		// A key that folds to a name only under Unicode rules is "?".
		"{\"Kind\":\"x\",\"ſkipped\":1}": `{"?":"integer|string"}`,
		`{}`:                             `{}`,
		`[]`:                             `[]`,
		`null`:                           `"null"`,
		`"text"`:                         `"string"`,
		`[1,{"name":"a"},"s"]`:           `["integer|object|string"]`,
	} {
		got, ok, cut := r.Shape(typ, []byte(body))
		require.True(t, ok, body)
		assert.False(t, cut, body)
		assert.Equal(t, want, got, body)
		assert.True(t, json.Valid([]byte(got)), got)
	}

	for _, body := range []string{"", "{oops", `{"a":1} {}`, "Петро", `{"a":1`} {
		_, ok, _ := r.Shape(typ, []byte(body))
		assert.False(t, ok, body)
	}

	// Deeper than a shape records: cut, still JSON.
	deep := strings.Repeat(`{"children":[`, 50) + strings.Repeat(`]}`, 50)
	got, ok, cut := r.Shape(typ, []byte(deep))
	require.True(t, ok)
	assert.True(t, cut)
	assert.True(t, json.Valid([]byte(got)), got)

	// Longer than the reader reads: cut, still JSON.
	long := `{"children":[` + strings.Repeat(`{"name":"aaaaaaaaaa"},`, 20000) + `{}]}`
	got, ok, cut = r.Shape(typ, []byte(long))
	require.True(t, ok)
	assert.True(t, cut)
	assert.Equal(t, `{"children":[{"name":"string"}]}`, got)

	// Cut inside the first key's value, or inside the first element: what
	// has no type yet is left out.
	pad := strings.Repeat("a", undoc.MaxScan+1000)
	for body, want := range map[string]string{
		`{"name":"` + pad + `"}`:                  `{}`,
		`{"zz":[{"q":"` + pad + `"}]}`:            `{"?":[{}]}`,
		`[{"children":["` + pad + `"]}]`:          `[{"?":[]}]`,
		`["` + pad + `"]`:                         `[]`,
		`"` + pad + `"`:                           `null`,
		`{"name":"a","children":[{"name":"` + pad: `{"name":"string","children":[{}]}`,
	} {
		got, ok, cut := r.Shape(typ, []byte(body))
		require.True(t, ok)
		assert.True(t, cut)
		assert.Equal(t, want, got)
	}
}

func TestNames(t *testing.T) {
	r := registry()
	names := r.Names(reflect.TypeFor[tree]())
	got := names.List()
	for _, k := range []string{"name", "children", "promoted", "opaque", "any", "own", "text", "bytes", "dict",
		"ptr", "reference", "destination", "grid", "kind", "counts", "labels"} {
		assert.Contains(t, got, strings.ToLower(k))
	}
	for _, k := range []string{"skipped", "untagged", "hidden", "-", "embedded"} {
		assert.NotContains(t, got, k)
	}
	assert.True(t, names.Has("NAME"))
	assert.False(t, names.Has("Kind"))
	assert.False(t, names.Has(""))

	// A type with its own decoder shows its keys only when registered.
	r.Keys(reflect.TypeFor[ownDecoder](), reflect.TypeFor[ownDecoder]())
	assert.Contains(t, r.Names(reflect.TypeFor[tree]()).List(), "hidden")
	got2, _, _ := r.Shape(reflect.TypeFor[tree](), []byte(`{"own":{"hidden":"x"}}`))
	assert.Equal(t, `{"own":{"hidden":"string"}}`, got2)
}

func TestMismatch(t *testing.T) {
	r := registry()
	r.Leaf(reflect.TypeFor[textValue](), undoc.String)
	typ := reflect.TypeFor[tree]()
	for body, want := range map[string]string{
		`{"children":[{"name":"a"},{"name":5}]}`:    "children[].name: expected a string, got a number",
		`{"grid":[[1],[1.5]]}`:                      "grid[][]: expected an integer, got a number with a fraction or an exponent",
		`{"grid":[[1],[99999999999999999999]]}`:     "grid[][]: expected an integer, got an integer out of range",
		`{"counts":{"IvanPetrenko":"x"}}`:           "counts: a value in the map: expected an integer, got a string",
		`{"dict":{"k":{"name":[1]}}}`:               "dict: a value in the map: expected a string, got an array",
		`{"dict":{"a":{},"k":5}}`:                   "dict: a value in the map: expected an object, got a number",
		`{"kind":5}`:                                "kind: expected a string, got a number",
		`{"children":{}}`:                           "children: expected an array, got an object",
		`[1]`:                                       "body: expected an object, got an array",
		`{"ptr":"x"}`:                               "ptr: expected an object, got a string",
		`{"bytes":5}`:                               "bytes: expected a string, got a number",
		`{"text":true}`:                             "text: expected a string, got a boolean",
		`{"children":[{"children":[{"name":{}}]}]}`: "children[].children[].name: expected a string, got an object",
	} {
		m, ok := r.Mismatch([]byte(body), typ)
		require.True(t, ok, body)
		assert.Equal(t, want, m.Text(), body)
	}
	for _, body := range []string{`{}`, `null`, `{"children":null,"ptr":null}`, `{"opaque":[1,{"x":2}],"any":7}`,
		`{"own":5}`, `{"unknown":{"deep":[1]}}`} {
		_, ok := r.Mismatch([]byte(body), typ)
		assert.False(t, ok, body)
	}
	m, ok := r.Mismatch([]byte(`[{"amount":"x"}]`), reflect.TypeFor[[]statementItem]())
	require.True(t, ok)
	assert.Equal(t, "[].amount", m.Path().String())
}

func TestEnumRegistry(t *testing.T) {
	r := registry()
	registered, known := r.EnumKnown(reflect.TypeFor[accountType](), "black")
	assert.True(t, registered)
	assert.True(t, known)
	registered, known = r.EnumKnown(reflect.TypeFor[accountType](), "newCard")
	assert.True(t, registered)
	assert.False(t, known)
	registered, _ = r.EnumKnown(reflect.TypeFor[string](), "black")
	assert.False(t, registered)
	assert.Equal(t, []reflect.Type{reflect.TypeFor[accountType]()}, r.EnumTypes())
}

func TestJSONTypes(t *testing.T) {
	for s, ok := range map[string]bool{
		"string": true, "integer|string": true, "array|boolean|integer|null|number|object|string": true, "bool": false,
		"string|integer": false, "": false, "string|": false, "string|string": false,
	} {
		_, got := undoc.ParseTypes(s)
		assert.Equal(t, ok, got, s)
	}
	assert.Equal(t, "boolean", undoc.Bool.String())
	assert.Equal(t, "integer|string", (undoc.Integer | undoc.String).String())
}

func TestEnumClass(t *testing.T) {
	for v, want := range map[string]string{
		"": "empty", "black": "lowercase", "fop2": "lowercase", "UAH": "UPPERCASE", "newCard": "camelCase",
		"NewCard": "PascalCase", "new_card": "snake_case", "NEW_CARD": "SCREAMING_SNAKE_CASE", "12345": "digits",
		"New_card": "other", "_": "other", "a b": "other", "Карта": "other", "1abc": "lowercase", "9Ab": "other",
	} {
		assert.Equal(t, want, undoc.EnumClass(v), v)
	}
}

type InnerA struct {
	ID    string `json:"id"`
	Same  string `json:"same"`
	Twice string `json:"twice"`
}

type InnerB struct {
	Same   int    `json:"same"`
	Twice  string // untagged: loses to the tagged one at its depth
	Hidden string `json:"hidden"`
	Plain  string `json:"Plain"`
}

type conflicts struct {
	InnerA
	*InnerB
	ID    int    `json:"id"` // shallower: hides InnerA's id
	Plain string // untagged and shallower: hides InnerB's Plain, shown as "?"
	Count int64  `json:"count,string"`
	Flag  bool   `json:"flag,omitempty,string"`
}

// The allowlist follows encoding/json: shallower fields win, ambiguous
// ones are dropped, an untagged winner is never named, and ",string"
// fields read a string.
func TestCollectFollowsEncodingJSON(t *testing.T) {
	r := registry()
	typ := reflect.TypeFor[conflicts]()
	got := r.Names(typ).List()
	assert.Equal(t, []string{"count", "flag", "hidden", "id", "twice"}, got)

	shape, ok, _ := r.Shape(typ, []byte(`{"id":1,"same":"x","twice":"t","Plain":"p","count":"5","flag":"true"}`))
	require.True(t, ok)
	assert.Equal(t, `{"twice":"string","id":"integer","count":"string","flag":"string","?":"string"}`, shape)

	for body, want := range map[string]string{
		`{"id":"x"}`:    "id: expected an integer, got a string",
		`{"count":5}`:   "count: expected a string, got a number",
		`{"count":"x"}`: "count: expected a string, got a string",
		`{"twice":1}`:   "twice: expected a string, got a number",
	} {
		m, ok := r.Mismatch([]byte(body), typ)
		require.True(t, ok, body)
		assert.Equal(t, want, m.Text(), body)
	}
	for _, body := range []string{`{"count":"5","flag":"false","same":[1],"Plain":"p"}`} {
		var v conflicts
		require.NoError(t, json.Unmarshal([]byte(body), &v), body)
		_, ok := r.Mismatch([]byte(body), typ)
		assert.False(t, ok, body)
	}
}

// The mismatch walk reads no more than the shape writer.
func TestMismatchBounded(t *testing.T) {
	r := registry()
	long := []byte(`[{"amount":"x","comment":"` + strings.Repeat("a", undoc.MaxScan) + `"}]`)
	_, ok := r.Mismatch(long, reflect.TypeFor[[]statementItem]())
	assert.False(t, ok)
	m, ok := r.Mismatch([]byte(`[{"amount":"x"}]`), reflect.TypeFor[[]statementItem]())
	require.True(t, ok)
	assert.Equal(t, "[].amount", m.Path().String())
}

// secondsRefusingNull stands for epoch.Seconds, whose own decoder fails on a
// JSON null.
type secondsRefusingNull int64

func (s *secondsRefusingNull) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseInt(string(b), 10, 64)
	*s = secondsRefusingNull(n)

	return err
}

type withSeconds struct {
	At     secondsRefusingNull `json:"at"`
	Amount int64               `json:"amount"`
}

// A struct that holds such a field reads null as unset (the SDK's
// UnmarshalJSON of the holder does), so null in it is not the mismatch.
func TestMismatch_nullInALeafIsNotAMismatch(t *testing.T) {
	r := registry()
	r.Leaf(reflect.TypeFor[secondsRefusingNull](), undoc.Integer)
	typ := reflect.TypeFor[withSeconds]()

	_, ok := r.Mismatch([]byte(`{"at":null}`), typ)
	assert.False(t, ok)

	// The first broken field is found past it.
	m, ok := r.Mismatch([]byte(`{"at":null,"amount":"x"}`), typ)
	require.True(t, ok)
	assert.Equal(t, "amount: expected an integer, got a string", m.Text())

	// Another JSON type in the field is still the mismatch.
	m, ok = r.Mismatch([]byte(`{"at":"1"}`), typ)
	require.True(t, ok)
	assert.Equal(t, "at: expected an integer, got a string", m.Text())
}
