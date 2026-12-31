package jsonfield_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

type base struct {
	ID string `json:"id"`
}

type item struct {
	Name string    `json:"name"`
	Sum  int64     `json:"sum"`
	At   time.Time `json:"at"`
	Paid *bool     `json:"paid"`
}

// strict decodes through a type of its own, as many types of the SDK do.
type strict struct {
	Count int
	Notes []item
}

func (s *strict) UnmarshalJSON(data []byte) error {
	type raw struct {
		Count int    `json:"count"`
		Notes []item `json:"notes"`
	}
	var w struct {
		raw
		Other string `json:"other"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	s.Count, s.Notes = w.Count, w.Notes

	return nil
}

var errPhone = errors.New("not a phone")

// phone quotes what it cannot read.
type phone string

func (p *phone) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if _, err := strconv.Atoi(s); err != nil {
		return fmt.Errorf("%w: %w", errPhone, err)
	}
	*p = phone(s)

	return nil
}

type answer struct {
	base
	Items  []item          `json:"items"`
	Strict strict          `json:"strict"`
	Phone  phone           `json:"phone"`
	Rate   float64         `json:"rate"`
	Tags   map[string]int  `json:"tags"`
	Any    json.RawMessage `json:"any"`
	Bare   uint8
}

func TestUnmarshal_namesTheFieldNotTheValue(t *testing.T) {
	const secret = "48150000999"
	for name, tc := range map[string]struct{ in, want string }{
		"number for a text":           {`{"items":[{"name":"a"},{"name":` + secret + `}]}`, `field "items[1].name" is not text`},
		"text for a whole number":     {`{"items":[{"sum":"` + secret + `"}]}`, `field "items[0].sum" is not a whole number`},
		"fraction for a whole number": {`{"items":[{"sum":` + secret + `.5}]}`, `field "items[0].sum" is not a whole number`},
		"number too big":              {`{"items":[{"sum":` + secret + secret + `}]}`, `field "items[0].sum" is not a whole number`},
		"too big for a small field":   {`{"Bare":` + secret + `}`, `field "Bare" is not a whole number`},
		"text for a bool":             {`{"items":[{"paid":"` + secret + `"}]}`, `field "items[0].paid" is not true or false`},
		"text for a list":             {`{"items":"` + secret + `"}`, `field "items" is not a list`},
		"text for an object":          {`{"items":["` + secret + `"]}`, `field "items[0]" is not an object`},
		"text for a number":           {`{"rate":"` + secret + `"}`, `field "rate" is not a number`},
		"embedded":                    {`{"id":` + secret + `}`, `field "id" is not text`},
		"another case of letters":     {`{"RATE":"` + secret + `"}`, `field "rate" is not a number`},
		"inside a type that decodes itself": {
			`{"strict":{"count":"` + secret + `"}}`, `field "strict.count" is not a whole number`,
		},
		"date": {`{"items":[{"at":"` + secret + `"}]}`, `field "items[0].at" is not a date`},
		"deep inside it": {
			`{"strict":{"count":1,"notes":[{"name":"a"},{"sum":"` + secret + `"}]}}`, `field "strict.notes[1].sum" is not a whole number`,
		},
		"date inside it": {
			`{"strict":{"count":1,"notes":[{"at":"` + secret + `"}]}}`, `field "strict.notes[0].at" is not a date`,
		},
		"another list":   {`["` + secret + `"]`, `not a JSON object`},
		"a key of a map": {`{"tags":{"` + secret + `":"` + secret + `"}}`, `field "tags" is not a whole number`},
		"a repeated key": {`{"rate":"` + secret + `","rate":1}`, ``},
		"an error of its own": {
			`{"phone":"x` + secret + `"}`, `field "phone": not a phone: strconv.Atoi: parsing "***": invalid syntax`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out answer
			err := jsonfield.Unmarshal([]byte(tc.in), &out)
			require.Error(t, err)
			if tc.want != "" {
				require.EqualError(t, err, tc.want)
			}
			// Error trackers report every level of the chain.
			for level := err; level != nil; level = errors.Unwrap(level) {
				assert.NotContains(t, fmt.Sprintf("%v %+v %#v", level, level, level), secret)
			}
			assert.NotContains(t, fmt.Sprintf("%v", err), secret)
		})
	}
}

func TestUnmarshal_errorTypes(t *testing.T) {
	var out answer
	var te *json.UnmarshalTypeError
	require.ErrorAs(t, jsonfield.Unmarshal([]byte(`{"items":[{"sum":"x"}]}`), &out), &te)
	assert.Equal(t, "string", te.Value)
	assert.Equal(t, "items.sum", te.Field)

	require.ErrorIs(t, jsonfield.Unmarshal([]byte(`{"phone":"abcdef"}`), &out), errPhone)

	var pe *time.ParseError
	require.ErrorAs(t, jsonfield.Unmarshal([]byte(`{"items":[{"at":"abcdef"}]}`), &out), &pe)

	var se *json.SyntaxError
	require.ErrorAs(t, jsonfield.Unmarshal([]byte(`{"rate":nope}`), &out), &se)

	var ie *json.InvalidUnmarshalError
	require.ErrorAs(t, jsonfield.Unmarshal([]byte(`{}`), out), &ie)
	require.ErrorAs(t, jsonfield.Unmarshal([]byte(`{}`), nil), &ie)
}

func TestUnmarshal_success(t *testing.T) {
	var out answer
	require.NoError(t, jsonfield.Unmarshal([]byte(`{"id":"a","rate":1.5,"strict":{"count":2},"phone":"12"}`), &out))
	assert.Equal(t, answer{base: base{ID: "a"}, Rate: 1.5, Strict: strict{Count: 2}, Phone: "12"}, out)
}

// rows decodes itself and counts how often.
type rows struct{ Items []item }

var rowsDecoded int

func (r *rows) UnmarshalJSON(data []byte) error {
	rowsDecoded++

	return json.Unmarshal(data, &r.Items)
}

// The field is found in few steps however long the list is, wherever the bad
// row stands, and when another row is bad in the same way.
func TestUnmarshal_longList(t *testing.T) {
	const n = 2000
	for _, bad := range []int{0, 1, n / 3, n - 1} {
		var in strings.Builder
		in.WriteString("[")
		for i := range n {
			sum := `7`
			if i == bad || i == n-1 {
				sum = `"s3cret"`
			}
			if i > 0 {
				in.WriteString(",")
			}
			fmt.Fprintf(&in, `{"name":"a","sum":%s,"paid":true}`, sum)
		}
		in.WriteString("]")
		rowsDecoded = 0
		var out rows
		err := jsonfield.Unmarshal([]byte(in.String()), &out)
		require.EqualError(t, err, fmt.Sprintf(`field "[%d].sum" is not a whole number`, bad))
		assert.LessOrEqual(t, rowsDecoded, 40)
	}
}

// Neither does it cost much among many keys, wherever the bad one stands.
func TestUnmarshal_manyKeys(t *testing.T) {
	const n = 5000
	for _, bad := range []int{0, n / 3, n - 1} {
		var in strings.Builder
		in.WriteString(`{`)
		for i := range n {
			if i == bad {
				in.WriteString(`"name":7,`)
			}
			fmt.Fprintf(&in, `"a%d":1,`, i)
		}
		in.WriteString(`"last":1}`)
		keysDecoded = 0
		err := jsonfield.Unmarshal([]byte(in.String()), new(keys))
		require.EqualError(t, err, `field "name" is not text`)
		assert.LessOrEqual(t, keysDecoded, 40)
	}
}

type keys struct{ Name string }

var keysDecoded int

func (k *keys) UnmarshalJSON(data []byte) error {
	keysDecoded++
	type plain keys

	return json.Unmarshal(data, (*plain)(k))
}

var (
	errNull    = errors.New("null is not a row")
	errTooMany = errors.New("more than 2 rows")
	errNoKind  = errors.New("no kind")
	errNever   = errors.New("never")
)

// noNulls is a row that refuses null, unlike most types.
type noNulls struct{ item }

func (n *noNulls) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return errNull
	}

	return json.Unmarshal(data, &n.item)
}

type pickyRows struct{ Items []noNulls }

func (r *pickyRows) UnmarshalJSON(data []byte) error { return json.Unmarshal(data, &r.Items) }

// kindFirst asks for kind before it reads the rest.
type kindFirst struct{ Sum int }

func (k *kindFirst) UnmarshalJSON(data []byte) error {
	var kind struct{ Kind string }
	if err := json.Unmarshal(data, &kind); err != nil {
		return err
	}
	if kind.Kind == "" {
		return errNoKind
	}
	type plain kindFirst

	return json.Unmarshal(data, (*plain)(k))
}

type never struct{}

func (*never) UnmarshalJSON([]byte) error { return errNever }

// fewRows refuses the list as a whole.
type fewRows struct{ Items []int }

func (r *fewRows) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &r.Items); err != nil {
		return err
	}
	if len(r.Items) > 2 {
		return errTooMany
	}

	return nil
}

func TestUnmarshal_rowsWithRulesOfTheirOwn(t *testing.T) {
	// Neither before nor after the bad row may a null stand for another.
	err := jsonfield.Unmarshal([]byte(`[{"sum":1},{"sum":2},{"sum":3},{"sum":"s3cret"}]`), new(pickyRows))
	require.EqualError(t, err, `field "[3].sum" is not a whole number`)
	// Nor may a key be left out that the type asks for first.
	err = jsonfield.Unmarshal([]byte(`{"kind":"a","x":0,"name":"n","sum":"s3cret","z":0}`), new(kindFirst))
	require.EqualError(t, err, `field "sum" is not a whole number`)
	// null is refused in the same words, so the field is not known to be it.
	err = jsonfield.Unmarshal([]byte(`{"a":1}`), new(never))
	require.EqualError(t, err, "never")

	err = jsonfield.Unmarshal([]byte(`[{"sum":1},{"sum":2},{"sum":"s3cret"},{"sum":4}]`), new(pickyRows))
	require.EqualError(t, err, `field "[2].sum" is not a whole number`)

	// No row is to blame, so none is named.
	err = jsonfield.Unmarshal([]byte(`[1,2,3]`), new(fewRows))
	require.ErrorIs(t, err, errTooMany)
	require.EqualError(t, err, "more than 2 rows")
}

// counted is a type that decodes itself and notes how much it was given.
type counted struct {
	A, B, C int
	Rows    []struct{ Sum int }
}

var countedBytes, countedCalls int

func (c *counted) UnmarshalJSON(data []byte) error {
	countedBytes += len(data)
	countedCalls++
	type plain counted

	return json.Unmarshal(data, (*plain)(c))
}

// With two faults the one that is named is one of them, whatever the order of
// the keys.
func TestUnmarshal_twoFaults(t *testing.T) {
	for _, body := range []string{
		`{"C":1,"B":"s3cret","A":"s3cret"}`, `{"A":"s3cret","B":"s3cret","C":1}`,
		`{"Rows":[{"Sum":1},{"Sum":"s3cret"},{"Sum":"s3cret"}],"B":"s3cret"}`,
		`{"Rows":[{"Sum":1,"Sun":2},{"Sum":"s3cret"}],"C":"s3cret","A":0,"B":0}`,
	} {
		err := jsonfield.Unmarshal([]byte(body), new(counted))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "s3cret")
		assert.Regexp(t, `^field "(A|B|C|Rows\[1\]\.Sum)" is not a whole number$`, err.Error())
		for _, fine := range []string{`"A":0`, `"B":0`, `"C":1`} {
			if strings.Contains(body, fine) {
				assert.NotContains(t, err.Error(), `"`+fine[1:2]+`"`, body)
			}
		}
	}
}

// The search decodes a bounded number of bytes beside the two times that the
// whole is decoded; past it the error has no name of a field.
func TestUnmarshal_largeAnswer(t *testing.T) {
	const budget = 2 << 20
	short, long := `{"Sum":1234567},`, `{"Sum":1234567,"Text":"`+strings.Repeat("x", 1000)+`"},`
	for _, c := range []struct {
		row  string
		rows int
		want string
	}{
		{short, 1000, `field "Rows[1000].Sum" is not a whole number`},
		{short, 5000, `field "Rows[5000].Sum" is not a whole number`},
		{long, 500, `field "Rows[500].Sum" is not a whole number`},
		{long, 3 * budget / len(long), "a value has another type"},
	} {
		body := `{"Rows":[` + strings.Repeat(c.row, c.rows) + `{"Sum":"s3cret"}]}`
		countedBytes, countedCalls = 0, 0
		err := jsonfield.Unmarshal([]byte(body), new(counted))
		require.EqualError(t, err, c.want)
		assert.LessOrEqual(t, countedBytes, budget+2*len(body), "%d bytes, %d calls", len(body), countedCalls)
	}
}

// Rows of a plain type are decoded once each on the way to the bad one.
func TestUnmarshal_manyPlainRows(t *testing.T) {
	const n = 10_000
	in := `{"rows":[` + strings.Repeat(`{"C":1},`, n) + `{"C":"s3cret"}]}`
	countedCalls = 0
	var out struct {
		Rows []struct{ C once } `json:"rows"`
	}
	err := jsonfield.Unmarshal([]byte(in), &out)
	require.EqualError(t, err, fmt.Sprintf(`field "rows[%d].C" is not a whole number`, n))
	assert.LessOrEqual(t, countedCalls, 2*n+20)
}

type once int

func (o *once) UnmarshalJSON(data []byte) error {
	countedCalls++

	return json.Unmarshal(data, (*int)(o))
}

// The worst cases of an answer of 6 MB and of one with 5000 keys.
func BenchmarkUnmarshal(b *testing.B) {
	const rows = 6 << 20 / 46
	list := `{"items":[` + strings.Repeat(`{"name":"abcdefghijk","sum":1234567,"paid":true},`, rows) + `{"sum":"x"}]}`
	big := `{"Rows":[` + strings.Repeat(`{"Sum":1234567},`, 6<<20/16) + `{"Sum":"x"}]}`
	half := `{"Rows":[` + strings.Repeat(`{"Sum":1234567},`, 900<<10/16) + `{"Sum":"x"}]}`
	var many strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&many, `"a%d":1,`, i)
	}
	for name, c := range map[string]struct {
		in  string
		out func() any
	}{
		"6 MB, plain rows":                  {list, func() any { return new(answer) }},
		"6 MB, a type with UnmarshalJSON":   {big, func() any { return new(counted) }},
		"900 KB, a type with UnmarshalJSON": {half, func() any { return new(counted) }},
		"5000 keys":                         {`{` + many.String() + `"name":7}`, func() any { return new(keys) }},
	} {
		for what, decode := range map[string]func([]byte, any) error{"encoding/json": json.Unmarshal, "jsonfield": jsonfield.Unmarshal} {
			b.Run(name+"/"+what, func(b *testing.B) {
				for b.Loop() {
					if decode([]byte(c.in), c.out()) == nil {
						b.Fatal("no error")
					}
				}
			})
		}
	}
}

// quoting is a type whose error repeats a part of a long value.
type quoting string

func (*quoting) UnmarshalJSON(data []byte) error { return fmt.Errorf("odd: %.12s", data) }

func TestUnmarshal_errorOfALongValue(t *testing.T) {
	var out struct{ Text quoting }
	err := jsonfield.Unmarshal([]byte(`{"Text":"s3cret `+strings.Repeat("x", 100_000)+`"}`), &out)
	require.ErrorContains(t, err, `field "Text"`)
	assert.NotContains(t, err.Error(), "s3cret")
}

func TestTextBefore(t *testing.T) {
	for body, want := range map[string]string{
		`{"id":"a","x":`: "a", `{"id":"a"`: "a", `{"id":"a"} text`: "a", `{"id":"a"}{"id":"b"}`: "a", `{"x":{"id":"b"},"ID":"a","y":tru`: "a",
		`{"id":"a","id":"b","x"`: "b", `{"id":"a","id":nul`: "a", `{"id":"a","x" 5`: "a",
		`{"id":"a`: "", `{"id":"a\`: "", `{"id":5,`: "", `{"x":{"id":"a"`: "", `{"x":1`: "", `[{"id":"a"}`: "", `"id"`: "", `<html>`: "", ``: "",
	} {
		if got := jsonfield.TextBefore([]byte(body), "id"); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}
