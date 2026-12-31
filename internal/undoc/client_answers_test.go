package undoc_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// Nothing inside a hidden field is told: not a name, a value or a type,
// also where the hidden name is a key of a map or one the model lacks.
func TestSensitiveField_NothingInside(t *testing.T) {
	type inner struct {
		Code int         `json:"code"`
		Type accountType `json:"type"`
	}
	type model struct {
		Gender inner                       `json:"gender"`
		Named  map[string]json.RawMessage  `json:"named"`
		Codes  map[string]int              `json:"codes"`
		Nested map[string]map[string]inner `json:"nested"`
	}
	r := registry()
	root := reflect.TypeFor[model]()

	t.Run("shape", func(t *testing.T) {
		for body, want := range map[string]string{
			`{"gender":{"code":1,"type":"x"}}`:             `{"gender":"string"}`,
			`{"named":{"gender":{"code":1}}}`:              `{"named":{"?":"string"}}`,
			`{"named":{"GENDER":[1],"documentType":true}}`: `{"named":{"?":"string"}}`,
			`{"named":{"a":1,"gender":{"code":1}}}`:        `{"named":{"?":"integer|string"}}`,
			`{"gender2":1,"a":{"documentType":[{"b":1}]}}`: `{"?":"integer|object"}`,
			`{"a":{"documentType":[{"b":1}]}}`:             `{"?":{"?":"string"}}`,
			`{"nested":{"a":{"gender":{"code":1}}}}`:       `{"nested":{"?":{"?":"string"}}}`,
		} {
			got, ok, _ := r.Shape(root, []byte(body))
			assert.True(t, ok)
			assert.Equal(t, want, got, body)
		}
	})
	t.Run("enum path", func(t *testing.T) {
		for _, segs := range [][]string{{"gender", "type"}, {"gender", "[]", "type"}, {"a", "gender", "b", "[]", "type"}} {
			hit := r.EnumHit(reflect.TypeFor[accountType](), undoc.PathOf(segs...), "newCard", undoc.Integer)
			assert.Empty(t, hit.Value())
			body := []byte(`{"gender":{"type":"newCard"}}`)
			rep := r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown,
				undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200, BodyType: root, Body: body}, &hit, nil)
			for _, out := range []string{string(rep.JSON()), rep.Warn(), rep.IssueURL()} {
				assert.NotContains(t, out, "newCard")
				assert.NotContains(t, out, "gender.")
				assert.NotContains(t, out, "gender%5B%5D.type")
			}
			assert.Contains(t, string(rep.JSON()), `"got":{"type":"string"}`)
		}
	})
	t.Run("mismatch", func(t *testing.T) {
		for body, want := range map[string]string{
			`{"gender":{"code":"x"}}`:             `gender: `,
			`{"codes":{"gender":"x"}}`:            `codes: `,
			`{"nested":{"gender":{"a":[]}}}`:      `nested: `,
			`{"nested":{"a":{"Gender":[7]}}}`:     `nested: `,
			`{"nested":{"a":{"documentType":7}}}`: `nested: `,
		} {
			m, ok := r.Mismatch([]byte(body), root)
			require.True(t, ok, body)
			assert.True(t, strings.HasPrefix(m.Text(), want), "%s: %s", body, m.Text())
			assert.Contains(t, m.Text(), "got a string", body)
			assert.NotContains(t, m.Path().String(), ".", body)
		}
	})
	t.Run("reason", func(t *testing.T) {
		for body, where := range map[string]string{
			`{"gender":7}`:                        "gender",
			`{"gender":{"code":"x"}}`:             "gender",
			`{"codes":{"gender":"x"}}`:            "a value in codes",
			`{"nested":{"gender":{"a":[]}}}`:      "a value in nested",
			`{"nested":{"a":{"gender":7}}}`:       "a value in nested",
			`{"nested":{"a":{"documentType":7}}}`: "a value in nested",
		} {
			rep := r.Build(testEnv, undoc.Unparsed, whereClientInfo, undoc.ReturnedDecodeError,
				undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200, BodyType: root, Body: []byte(body)}, nil, nil)
			assert.Contains(t, rep.Reason(), ", and "+where+" was a value, which the SDK could not read;", body)
			assert.Contains(t, string(rep.JSON()), `"got":{"type":"string"}`, body)
		}
	})
	t.Run("the walk", func(t *testing.T) {
		fresh(t)
		body := `{"gender":{"type":"newCard"}}`
		c := answerOf(r, 200, model{}, body)
		assert.Equal(t, []string{"gender was a value"}, c.look(t, new(model), body))
		assert.Empty(t, c.look(t, new(model), `{"gender":{"type":"other"}}`), "one behaviour, whatever the value")

		// Each value of a hidden field is one of the 256.
		type list struct {
			Genders []accountType `json:"gender"`
			Type    accountType   `json:"type"`
		}
		c = answerOf(r, 200, list{}, "{}")
		many := func(n int, then string) string {
			var values []string
			for i := range n {
				values = append(values, fmt.Sprintf(`"v%d"`, i))
			}

			return `{"gender":[` + strings.Join(values, ",") + `],"type":"` + then + `"}`
		}
		assert.Equal(t, []string{"gender[] was a value", `type was "a"`}, c.look(t, new(list), many(255, "a")))
		assert.Empty(t, c.look(t, new(list), many(256, "b")))
	})
}

// Only the first 256 different values of an answer are looked at, new or
// reported already, and at most four new ones are reported at once.
func TestAnswerValues_LooksAtTheFirst(t *testing.T) {
	fresh(t)
	values := make([]string, 300)
	for i := range values {
		values[i] = fmt.Sprintf("v%d", i)
	}
	c := answerOf(registry(), 200, clientInfo{}, accounts())
	for at := range slices.Chunk(values, 4) {
		assert.Len(t, c.look(t, new(clientInfo), accounts(at...)), len(at))
	}
	behind := func(n int, then ...string) []string {
		return c.look(t, new(clientInfo), accounts(append(slices.Clone(values[:n]), then...)...))
	}
	assert.Equal(t, []string{`accounts[].type was "a"`}, behind(255, "a"))
	assert.Empty(t, behind(256, "b"))
	assert.Equal(t, []string{`accounts[].type was "c"`, `accounts[].type was "d"`}, behind(254, "c", "d", "e"), "new ones count too")
	assert.Equal(t, []string{`accounts[].type was "f"`}, behind(255, "v0", "v1", "black", "", "f"), "a value once, and only unknown ones")
	assert.Len(t, behind(0, "g", "h", "i", "j", "k"), 4)
}

func TestAnswerMissing(t *testing.T) {
	fresh(t)
	called := make(chan string, 9)
	undoc.Configure(&undoc.Settings{Autoreport: true, OnReport: func(r *undoc.Report) { called <- r.Reason() }})
	c := answerOf(registry(), 200, clientInfo{}, `{"name":"`+markers[1]+`"}`)
	c.Action = undoc.ReturnedDecodeError
	c.at.URL = "http://127.0.0.1:0"
	for range 3 {
		c.at.Missing(c.Answer, "clientId")
		c.at.Missing(c.Answer, "accounts[].type")
	}
	require.Equal(t, 2, c.log.len(), "one warn for each field")
	text := c.log.attr(0, "text")
	assert.Contains(t, text, "GET /personal/client-info answered 200, and clientId was missing; returned a decode error.")
	assert.Contains(t, c.log.attr(1, "text"), "and accounts[].type was missing;")
	assert.Contains(t, text, "nothing has been sent")
	assert.Contains(t, text, "never sends")
	assert.NotContains(t, text, "Autoreport is on")
	assertNoMarker(t, "warn", text)
	undoc.WaitIdle()
	assert.False(t, undoc.Started(), "neither sent nor given to OnReport")
	assert.Empty(t, called)

	built := undoc.Built()
	c.at.Missing(c.Answer, "clientId")
	assert.Equal(t, built, undoc.Built(), "nothing is left to do, so no report is built")
}

// A capture of monobanktest gets what OnReport would get.
func TestAnswerMissing_NotCaptured(t *testing.T) {
	fresh(t)
	stop, ok := undoc.Capture(func(r *undoc.Report) { t.Error(r.Reason()) })
	require.True(t, ok)
	defer stop()
	c := answerOf(registry(), 200, clientInfo{}, `{}`)
	c.Answer.Missing("clientId")
	assert.Equal(t, 1, c.log.len())
}

// A path that is not one of the model's fields is not shown.
func TestAnswerMissing_UnknownPath(t *testing.T) {
	fresh(t)
	c := answerOf(registry(), 200, clientInfo{}, `{}`)
	c.at.Missing(c.Answer, markers[7])
	c.at.Missing(c.Answer, "accounts."+markers[7])
	for i := range c.log.len() {
		assertNoMarker(t, "warn", c.log.attr(i, "text"))
	}
}

// null where the model is a list or an object is a value of another type.
func TestAnswerUnparsed_Null(t *testing.T) {
	fresh(t)
	c := answerOf(registry(), 200, clientInfo{}, ` null`)
	c.Action = undoc.ReturnedDecodeError
	c.at.Unparsed(c.Answer, fmt.Errorf("null"))
	require.Equal(t, 1, c.log.len())
	assert.Contains(t, c.log.attr(0, "text"), "and the body was null where the SDK expects an object; returned a decode error.")
}

// number reads an integer or its text; the shape says what it stands for.
type number int

func (*number) ReadsAs() reflect.Type { return reflect.TypeFor[int]() }

func (n *number) UnmarshalJSON(b []byte) error {
	return json.Unmarshal([]byte(strings.Trim(string(b), `"`)), (*int)(n))
}

// maybe keeps a value that fits and drops any other.
type maybe[T any] struct{ V T }

func (*maybe[T]) ReadsAs() reflect.Type { return reflect.TypeFor[T]() }

func (m *maybe[T]) UnmarshalJSON(b []byte) error {
	_ = json.Unmarshal(b, &m.V)

	return nil
}

// A type whose decoder reads another type's JSON has that type's names and
// expected type, and what its decoder accepts is no mismatch.
func TestReadsAs(t *testing.T) {
	type party struct {
		Name string      `json:"name"`
		Type accountType `json:"type"`
	}
	type model struct {
		Party  maybe[party]          `json:"party"`
		List   maybe[[]maybe[party]] `json:"list"`
		Code   number                `json:"code"`
		Amount int                   `json:"amount"`
	}
	r := registry()
	root := reflect.TypeFor[model]()
	shape, _, _ := r.Shape(root, []byte(`{"party":{"name":1,"x":2},"list":[{"name":"a"}],"code":"980"}`))
	assert.Equal(t, `{"party":{"name":"integer","?":"integer"},"list":[{"name":"string"}],"code":"string"}`, shape)
	for body, want := range map[string]string{
		`{"party":5,"list":{},"code":"980","amount":"x"}`:            "amount: expected an integer, got a string",
		`{"party":{"name":1},"list":[{"type":2}],"code":"UAH"}`:      "code: expected an integer, got a string",
		`{"party":{"name":1},"list":[{"type":2}],"code":{"name":1}}`: "code: expected an integer, got an object",
	} {
		m, ok := r.Mismatch([]byte(body), root)
		if assert.True(t, ok, body) {
			assert.Equal(t, want, m.Text(), body)
		}
	}
	_, ok := r.Mismatch([]byte(`{"party":[],"list":7,"code":"980","amount":1}`), root)
	assert.False(t, ok)
	assert.Empty(t, r.Undescribed(reflect.TypeFor[number]()))
}

// A type that decodes itself through the names of another struct, or a list
// of them.
func TestKeys_List(t *testing.T) {
	type row struct {
		ID   string      `json:"id"`
		Type accountType `json:"type"`
	}
	type page struct{ Rows []row }
	r := registry()
	r.Keys(reflect.TypeFor[page](), reflect.TypeFor[[]row]())
	shape, _, _ := r.Shape(reflect.TypeFor[page](), []byte(`[{"id":"a","b":1}]`))
	assert.Equal(t, `[{"id":"string","?":"integer"}]`, shape)
}

func TestNotice_KeepsTheLoggerOfTheCall(t *testing.T) {
	fresh(t)
	h := &records{}
	undoc.Configure(&undoc.Settings{Logger: slog.New(h)})
	c := answerOf(registry(), 200, clientInfo{}, `{}`)
	c.at.Missing(c.Answer, "clientId")
	assert.Equal(t, 0, h.len())
	assert.Equal(t, 1, c.log.len())
}
