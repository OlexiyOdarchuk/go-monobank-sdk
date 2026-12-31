package undoc_test

import (
	"errors"
	"log/slog"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// fieldError is an error of a package that says which field it is about.
type fieldError struct {
	path    string
	missing bool
}

func (fieldError) Error() string             { return "x" }
func (e fieldError) FieldAt() (string, bool) { return e.path, e.missing }

type payRow struct {
	ID     string       `json:"id"`
	Amount int          `json:"amount"`
	Ccy    currencyCode `json:"ccy"`
	Gender gender       `json:"gender"`
}

type payList struct {
	List []payRow `json:"list"`
}

func payAnswer(body string) undoc.Answer {
	return undoc.Answer{
		Where: whereClientInfo, Action: undoc.ReturnedDecodeError, Models: registry(),
		Seen: func() undoc.SeenParts {
			return undoc.SeenParts{
				Client: undoc.ClientPersonal, Attempt: 1, Status: 200,
				BodyType: reflect.TypeFor[payList](), Body: []byte(body),
			}
		},
	}
}

// The report is about the field that the error names, whatever else in the
// body does not fit.
func TestAnswer_Unparsed_FieldAt(t *testing.T) {
	const amount = `{"path":"list[].amount","type":"integer"},"got":`
	for name, tt := range map[string]struct{ body, at, want string }{
		"a field":            {`{"list":[{"id":5,"amount":1},{"id":5,"amount":"SECRET"}]}`, "list[1].amount", amount + `{"type":"string"}`},
		"inside the field":   {`{"list":[{"id":"a","amount":true}]}`, "list", amount + `{"type":"boolean"}`},
		"it decodes":         {`{"list":[{"amount":-1}]}`, "list[0].amount", amount + `{"type":"integer"}`},
		"a row":              {`{"list":[{},null]}`, "list[1]", `{"path":"list[]","type":"object"},"got":{"type":"null"}`},
		"a hidden field":     {`{"list":[{"gender":5}]}`, "list[0].gender", `{"path":"list[].gender","type":"string"},"got":{"type":"string"}`},
		"reads like another": {`{"list":[{"id":5,"ccy":"SECRET"}]}`, "list[0].ccy", `{"path":"list[].ccy","type":"integer"},"got":{"type":"string"}`},
		"no such row":        {`{"list":[{"amount":"SECRET"}]}`, "list[7].amount", amount + `{"type":"string"}`},
		"no such name":       {`{"list":[{"amount":"SECRET"}]}`, "SECRET", amount + `{"type":"string"}`},
	} {
		t.Run(name, func(t *testing.T) {
			got := capture(t)
			payAnswer(tt.body).Unparsed(errors.Join(errors.New("y"), fieldError{path: tt.at}))
			require.Len(t, *got, 1)
			assert.Contains(t, string((*got)[0].JSON()), `"expected":`+tt.want)
			assert.NotContains(t, (*got)[0].Warn()+string((*got)[0].JSON()), "SECRET")
		})
	}
}

// Each field has a report of its own, and none when it comes again.
func TestAnswer_Unparsed_FieldAtOnce(t *testing.T) {
	got := capture(t)
	for _, at := range []string{"list[0].id", "list[0].amount", "list[0].id", "list[0].amount"} {
		payAnswer(`{"list":[{"id":5,"amount":"x"}]}`).Unparsed(fieldError{path: at})
	}
	assert.Len(t, *got, 2)
}

// The warn names a missing field without its row.
func TestAnswer_Missing_WithoutPositions(t *testing.T) {
	var h answerer
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	a := payAnswer(`{"list":[{}]}`)
	a.Logger = slog.New(&h)
	a.Missing("list[12].amount")
	require.Len(t, h.warns, 1)
	assert.Contains(t, h.warns[0], ", and list[].amount was missing")
}

// A type may be described after the registry was used.
func TestReadsLike_afterASchema(t *testing.T) {
	r := undoc.NewRegistry()
	body, row := []byte(`{"ccy":"UAH"}`), reflect.TypeFor[payRow]()
	r.Mismatch(body, row)
	r.ReadsLike(reflect.TypeFor[currencyCode](), reflect.TypeFor[wireCurrency]())
	_, ok := r.Mismatch(body, row)
	assert.False(t, ok)
}

// A type that is read like another takes what that one takes.
func TestReadsLike(t *testing.T) {
	for body, want := range map[string]bool{`1`: false, `"UAH"`: false, `null`: false, `"two"`: true, `1.5`: true, `true`: true} {
		m, ok := registry().Mismatch([]byte(`{"ccy":`+body+`}`), reflect.TypeFor[payRow]())
		assert.Equal(t, want, ok, body)
		if ok {
			assert.Contains(t, m.Text(), "ccy: expected an integer, got ", body)
		}
	}
}

// A hidden field is always shown as a string: the path ends at its name, and
// the expected type is its own in the model.
func TestHiddenField_Paths(t *testing.T) {
	type inner struct {
		Type string `json:"type"`
	}
	type model struct {
		List []struct {
			Gender       []inner `json:"gender"`
			DocumentType inner   `json:"documentType"`
		} `json:"list"`
	}
	for name, tt := range map[string]struct{ body, at, path, expected string }{
		"a list, its row":      {`{"list":[{"gender":[{"type":"x"}]}]}`, "list[0].gender[0]", "list[].gender", "array"},
		"a list, a field":      {`{"list":[{"gender":[{"type":5}]}]}`, "list[0].gender[0].type", "list[].gender", "array"},
		"a list, no such row":  {`{"list":[{"gender":[]}]}`, "list[0].gender[7].type", "list[].gender", "array"},
		"a list, by the body":  {`{"list":[{"gender":[{"type":5}]}]}`, "", "list[].gender", "array"},
		"no list, by the body": {`{"list":[{"gender":5}]}`, "", "list[].gender", "array"},
		"an object":            {`{"list":[{"documentType":{"type":"x"}}]}`, "list[0].documentType.type", "list[].documentType", "object"},
		"an object, the row":   {`{"list":[{"documentType":{"type":5}}]}`, "list[0]", "list[].documentType", "object"},
		"an object, any name":  {`{"list":[{"documentType":{}}]}`, "list[0].documentType.x", "list[].documentType", "object"},
	} {
		t.Run(name, func(t *testing.T) {
			a := payAnswer(tt.body)
			seen := a.Seen()
			seen.BodyType = reflect.TypeFor[model]()
			a.Seen = func() undoc.SeenParts { return seen }

			got := capture(t)
			a.Unparsed(fieldError{path: tt.at})
			require.Len(t, *got, 1)
			assert.Contains(t, string((*got)[0].JSON()),
				`"expected":{"path":"`+tt.path+`","type":"`+tt.expected+`"},"got":{"type":"string"}`)
			if tt.at == "" || tt.at == "list[0]" {
				return
			}

			var h answerer
			a.Logger = slog.New(&h)
			a.Missing(tt.at)
			require.Len(t, h.warns, 1)
			assert.Contains(t, h.warns[0], ", and "+tt.path+" was missing")
			assert.Contains(t, h.warns[0], tt.expected)
		})
	}
}
