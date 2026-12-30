package jsonfield_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
			`{"phone":"` + secret + `x"}`, `field "phone": not a phone: strconv.Atoi: parsing "***": invalid syntax`,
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
