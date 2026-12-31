package lenient

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

type inner struct {
	ID   string `json:"id"`
	N    int    `json:"n"`
	Deep *inner `json:"deep"`
}

type base struct {
	Text  string `json:"text"`
	Count int    `json:"count"`
}

type model struct {
	base

	Count coded    `json:"count"` // instead of that of base
	List  []inner  `json:"list"`
	Need  *inner   `json:"need"`
	Tags  []string `json:"tags"`
}

// coded reads 1 and "1".
type coded int

func (c *coded) UnmarshalJSON(data []byte) error {
	return json.Unmarshal([]byte(strings.Trim(string(data), `"`)), (*int)(c))
}

func paths(fields []Field) []string {
	out := []string{}
	for _, f := range fields {
		out = append(out, strings.Join(f.Path, ".")+"="+string(f.Raw))
	}

	return out
}

func TestAnswer(t *testing.T) {
	strict := []string{"need", "need.id", "list[].id"}
	for body, tc := range map[string]struct {
		want    model
		dropped []string
	}{
		`{"text":"a","count":"1","new":{}}`: {model{base: base{Text: "a"}, Count: 1}, []string{}},
		`{"text":5,"count":"1"}`:            {model{Count: 1}, []string{"text=5"}},
		`{"TEXT":5,"count":2,"new":{}}`:     {model{Count: 2}, []string{"text=5"}},
		`{"count":"x","text":"a"}`:          {model{base: base{Text: "a"}}, []string{`count="x"`}},
		`{"tags":["a",5,{},"b"]}`:           {model{Tags: []string{"a", "b"}}, []string{"tags.[]=5", "tags.[]={}"}},
		`{"tags":"a"}`:                      {model{}, []string{`tags="a"`}},
		`{"need":{"id":"a","n":"x","deep":{"id":"b","n":[]}}}`: {
			model{Need: &inner{ID: "a", Deep: &inner{ID: "b"}}}, []string{`need.n="x"`, `need.deep.n=[]`},
		},
		// The row goes as a whole, for the id it needs.
		`{"list":[{"id":"a","n":"x"},{"id":5,"n":"x"},7]}`: {
			model{List: []inner{{ID: "a"}}}, []string{`list.[].n="x"`, `list.[]={"id":5,"n":"x"}`, "list.[]=7"},
		},
	} {
		var got model
		a := Into(&got, strict...)
		require.NoError(t, json.Unmarshal([]byte(body), a), body)
		assert.Equal(t, tc.want, got, body)
		assert.Equal(t, tc.dropped, paths(a.Dropped()), body)
		assert.Same(t, &got, a.Model())
	}
	for body, want := range map[string]string{
		`{"need":5}`:                        `field "need" is not an object`,
		`{"text":5,"need":{"id":["MARK"]}}`: `field "need.id" is not text`,
		`[]`:                                `not a JSON object`,
		`"MARK"`:                            `not a JSON object`,
	} {
		got := model{Tags: []string{"kept"}}
		err := jsonfield.Unmarshal([]byte(body), Into(&got, strict...))
		require.EqualError(t, err, want, body)
		assert.Equal(t, model{Tags: []string{"kept"}}, got, body)
		_, typed := errors.AsType[*json.UnmarshalTypeError](err)
		assert.True(t, typed, body)
	}
	require.Error(t, json.Unmarshal([]byte(`{`), Into(new(model))))
}

// An answer with nothing right in it does not keep all of it.
func TestAnswer_keepsNotTooMany(t *testing.T) {
	var got model
	a := Into(&got)
	require.NoError(t, json.Unmarshal(fmt.Appendf(nil, `{"tags":[%s1]}`, strings.Repeat("1,", 1000)), a))
	assert.Empty(t, got.Tags)
	assert.Len(t, a.Dropped(), maxDropped)
}

// The field of the outer struct hides one of the same name, as in encoding/json.
func TestAnswer_hiddenField(t *testing.T) {
	type hidden struct {
		M string `json:"n"`
	}
	type outer struct {
		N int `json:"n"`
		hidden
	}
	type inside struct {
		hidden
		N []int `json:"n"`
	}
	f, ok := field(reflect.TypeFor[outer](), "n")
	assert.True(t, ok)
	assert.Equal(t, reflect.Int, f.Type.Kind())
	f, ok = field(reflect.TypeFor[inside](), "n")
	assert.True(t, ok)
	assert.Equal(t, reflect.Slice, f.Type.Kind())
}
