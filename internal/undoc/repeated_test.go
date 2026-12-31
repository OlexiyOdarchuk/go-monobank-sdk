package undoc

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type repeatItem struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Kind   string `json:"kind"`
}

type repeatBody struct {
	Type   string                `json:"type"`
	Item   *repeatItem           `json:"item"`
	List   []repeatItem          `json:"list"`
	ByName map[string]repeatItem `json:"byName"`
	Any    any                   `json:"any"`
}

func TestRepeatedKey(t *testing.T) {
	r := NewRegistry()
	for _, c := range []struct{ body, folded, exact string }{
		{`{}`, "", ""},
		{`null`, "", ""},
		{`[{"a":1},{"a":1}]`, "", ""},
		{`{"type":"a","type":"a"}`, "type", "type"},
		{`{"type":"a","\u0074ype":"b"}`, "type", "type"},
		{`{"item":{"id":"a","status":"b","id":"c"}}`, "item.id", "item.id"},
		{`{"list":[{"id":"a"},{"id":"b","id":"c"}]}`, "list[].id", "list[].id"},
		{`{"list":[[{"id":"b","id":"c"}]]}`, "list[][].?", "list[][].?"},
		{`{"item":{"id":"a"},"list":[],"item":{}}`, "item", "item"},
		// The same name in two objects is no repeat.
		{`{"type":"a","item":{"type":1,"id":"a"},"list":[{"id":"a"},{"id":"a"}],"id":1}`, "", ""},
		// encoding/json matches the names of a field in any case, by the
		// simple folding of Unicode: U+017F is an s, U+212A a k.
		{`{"type":"a","TYPE":"b"}`, "type", ""},
		{`{"Type":"a","TYPE":"b"}`, "type", ""},
		{`{"item":{"status":"a","\u017ftatus":"b"}}`, "item.status", ""},
		{`{"item":{"kind":"a","\u212aind":"b"}}`, "item.kind", ""},
		{`{"ITEM":{"Id":"a","iD":"b"}}`, "item.id", ""},
		// A key that is no name of the model, and one of a map, is exact.
		{`{"new":1,"New":2}`, "", ""},
		{`{"new":1,"new":2}`, "?", "?"},
		{`{"new":{"id":1,"ID":2}}`, "", ""},
		{`{"new":{"in":[{"id":1,"id":2}]}}`, "?", "?"},
		{`{"any":{"id":1,"ID":2}}`, "", ""},
		{`{"any":{"id":1,"id":2}}`, "any.?", "any.?"},
		{`{"byName":{"a":{},"A":{}}}`, "", ""},
		{`{"byName":{"a":{},"a":{}}}`, "byName.?", "byName.?"},
		{`{"byName":{"secret":{"id":"a","ID":"b"}}}`, "byName.?", ""},
		// A value of another type than the model's is looked through too.
		{`{"type":{"x":1,"x":2}}`, "type.?", "type.?"},
		{`{"item":[{"id":1,"id":2}]}`, "item[].?", "item[].?"},
		{`{"new":1e400,"type":"\ud800"}`, "", ""},
		{`{"new":1e400,"type":1,"type":2}`, "type", "type"},
		{`{"":1,"":2}`, "?", "?"},
	} {
		for _, m := range []struct {
			how  KeyMatch
			want string
		}{{FoldedKeys, c.folded}, {ExactKeys, c.exact}} {
			got, isJSON := r.RepeatedKey([]byte(c.body), reflect.TypeFor[repeatBody](), m.how)
			assert.True(t, isJSON, c.body)
			assert.Equal(t, m.want, got, "%s, %v", c.body, m.how)
		}
	}
}

// A repeat in a body that is not JSON, or that is nested deeper than
// encoding/json reads, is none: the body has another fault.
func TestRepeatedKey_notJSON(t *testing.T) {
	nested := func(n int) string { return `{"type":1,"type":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}` }
	for body, want := range map[string]bool{
		``: false, `{"type":1,"type":2`: false, `{"type":1,"type":2} x`: false,
		nested(9_999): true, nested(10_000): false,
	} {
		got, isJSON := NewRegistry().RepeatedKey([]byte(body), reflect.TypeFor[repeatBody](), FoldedKeys)
		assert.Equal(t, want, isJSON, "%.30s", body)
		assert.Equal(t, want, got == "type", "%.30s", body)
	}
}

// A path is cut where a title's is, so that a deep body gives no long reason.
func TestRepeatedKey_longPathIsCut(t *testing.T) {
	at := func(n int) string {
		body := `{"list":` + strings.Repeat("[", n) + `{"a":1,"a":2}` + strings.Repeat("]", n) + `}`
		got, _ := NewRegistry().RepeatedKey([]byte(body), reflect.TypeFor[repeatBody](), FoldedKeys)

		return got
	}
	// "list" with 47 times "[]" and ".?", or with 48 times "[]", is 100 bytes.
	assert.Equal(t, "list"+strings.Repeat("[]", 47)+".?", at(47))
	for _, n := range []int{48, 49, 9_000} {
		assert.Equal(t, "list"+strings.Repeat("[]", 48)+"...", at(n), n)
	}
}

// refRepeats is another way to the same answer: it takes each object apart
// as raw text, and matches names with strings.EqualFold.
func refRepeats(raw []byte, t reflect.Type) bool {
	switch raw[0] {
	case '[':
		var items []json.RawMessage
		_ = json.Unmarshal(raw, &items)
		var elem reflect.Type
		if t != nil && t.Kind() == reflect.Slice {
			elem = t.Elem()
		}
		for _, item := range items {
			if refRepeats(item, elem) {
				return true
			}
		}
	case '{':
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		_, _ = dec.Token()
		var keys []string
		for dec.More() {
			tok, _ := dec.Token()
			key := tok.(string)
			var value json.RawMessage
			_ = dec.Decode(&value)
			child, named := reflect.Type(nil), false
			for t != nil && t.Kind() == reflect.Pointer {
				t = t.Elem()
			}
			if t != nil && t.Kind() == reflect.Struct {
				for i := range t.NumField() {
					if strings.EqualFold(t.Field(i).Tag.Get("json"), key) {
						child, named = t.Field(i).Type, true
					}
				}
			} else if t != nil && t.Kind() == reflect.Map {
				child = t.Elem()
			}
			for _, k := range keys {
				if k == key || named && strings.EqualFold(k, key) {
					return true
				}
			}
			keys = append(keys, key)
			if refRepeats(value, child) {
				return true
			}
		}
	}

	return false
}

func TestRepeatedKey_likeAReference(t *testing.T) {
	rnd := rand.New(rand.NewPCG(6, 56))
	names := []string{"type", "Type", "item", "list", "LIST", "byName", "any", "id", "ID", "status", "\u017ftatus", "new", "New", "other"}
	var value func(depth int) string
	value = func(depth int) string {
		kind := rnd.IntN(5)
		if depth == 0 {
			kind = 0
		}
		var parts []string
		for range rnd.IntN(4) * min(kind, 1) {
			parts = append(parts, value(depth-1))
		}
		switch kind {
		case 0:
			return `1`
		case 1:
			return "[" + strings.Join(parts, ",") + "]"
		default:
			for i, p := range parts {
				parts[i] = fmt.Sprintf("%q:%s", names[rnd.IntN(len(names))], p)
			}

			return "{" + strings.Join(parts, ", ") + "}"
		}
	}
	r, repeats := NewRegistry(), 0
	const rounds = 20_000
	for range rounds {
		body := []byte(value(4))
		got, isJSON := r.RepeatedKey(body, reflect.TypeFor[repeatBody](), FoldedKeys)
		want := refRepeats(body, reflect.TypeFor[repeatBody]())
		if !isJSON || (got != "") != want {
			t.Fatalf("%s: %q, want a repeat: %v", body, got, want)
		}
		if want {
			repeats++
		}
	}
	assert.Greater(t, repeats, rounds/20, "the bodies have repeats")
	assert.Less(t, repeats, rounds*19/20, "and some have none")
}

// Neither many keys in one object nor many levels cost more than their
// length: comparing each key with every other would take minutes here.
func TestRepeatedKey_isLinear(t *testing.T) {
	var wide strings.Builder
	for i := range 300_000 {
		fmt.Fprintf(&wide, `"k%d":0,`, i)
	}
	deep := strings.Repeat(`{"a":[`, 4_900) + strings.Repeat(`]}`, 4_900)
	start := time.Now()
	for body, want := range map[string]string{
		`{` + wide.String() + `"k":0}`:                         "",
		`{` + wide.String() + `"k0":0}`:                        "?",
		`[` + strings.Repeat(deep+",", 100) + `{"a":0,"a":0}]`: "[].?",
	} {
		got, isJSON := NewRegistry().RepeatedKey([]byte(body), reflect.TypeFor[repeatBody](), FoldedKeys)
		assert.True(t, isJSON)
		assert.Equal(t, want, got)
	}
	assert.Less(t, time.Since(start), 30*time.Second)
}
