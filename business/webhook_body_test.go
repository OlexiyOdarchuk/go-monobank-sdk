package business

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
)

// maxJSONDepth is how deep encoding/json reads (maxNestingDepth in its
// scanner); a body nested one level more is not read by it at all.
const maxJSONDepth = 10_000

func whDeepArray(depth int) string {
	return strings.Repeat("[", depth) + strings.Repeat("]", depth)
}

func whDeepObject(depth int) string {
	return strings.Repeat(`{"a":`, depth) + `1` + strings.Repeat("}", depth)
}

// A field of the wrong type is named by the type it has, however deep the
// rest of the body is nested: the reason is the one a shallow body gets.
func TestUnparsedWebhook_DeepBodyNamesType(t *testing.T) {
	const (
		versionKey = `"version":1`
		idKey      = `"id":"pay"`
		reverseKey = `"reverse":false`
		debit      = `{"name":"PRIVATE"}`
		newKey     = `"new":42`
	)
	for _, depth := range []int{1, maxJSONDepth - 10, maxJSONDepth + 1, 100_000} {
		array, object := whDeepArray(depth), whDeepObject(depth)
		for _, c := range []struct{ name, body, want string }{
			// The wrongly typed value is the deep one.
			{"array", whReplace(t, idKey, `"id":`+array), "payment.id: expected a string, got an array"},
			{"object", whReplace(t, debit, `{"name":`+object+`}`),
				"payment.ultimateDebit.name: expected a string, got an object"},
			{"object in an array", whReplace(t, debit, `{"idCode":[`+object+`]}`),
				"payment.ultimateDebit.idCode: expected a string, got an array"},
			{"object in an object", whReplace(t, debit, `{"name":{"x":`+object+`}}`),
				"payment.ultimateDebit.name: expected a string, got an object"},
			{"payment", whReplace(t, `"payment":`, `"payment":`+array+`,"p":`),
				"payment: expected an object, got an array"},
			// The wrongly typed value is shallow, the depth is in another key.
			{"array, deep sibling after", strings.Replace(whReplace(t, idKey, `"id":[]`), newKey, `"new":`+array, 1),
				"payment.id: expected a string, got an array"},
			{"array, deep sibling before", strings.Replace(whReplace(t, idKey, `"id":[]`), versionKey, `"version":`+object, 1),
				"payment.id: expected a string, got an array"},
			{"object, deep sibling before", strings.Replace(whReplace(t, debit, `{"name":{}}`), versionKey, `"version":`+array, 1),
				"payment.ultimateDebit.name: expected a string, got an object"},
			{"object, deep sibling after", strings.Replace(whReplace(t, debit, `{"name":{"b":[1]}}`), newKey, `"new":`+object, 1),
				"payment.ultimateDebit.name: expected a string, got an object"},
			{"string", strings.Replace(whReplace(t, reverseKey, `"reverse":"\ud800"`), newKey, `"new":`+array, 1),
				"payment.reverse: expected a boolean, got a string"},
			{"string, deep sibling before", strings.Replace(whReplace(t, reverseKey, `"reverse":"\ud800"`), versionKey, `"version":`+array, 1),
				"payment.reverse: expected a boolean, got a string"},
			{"string that is not valid Unicode", strings.Replace(whReplace(t, idKey, `"id":"\ud800"`), newKey, `"new":`+array, 1),
				"payment.id: expected a string, got a string that is not valid Unicode"},
			{"string of a deep ultimateDebit", strings.Replace(whReplace(t, debit, `{"name":"\udc00"}`), newKey, `"new":`+object, 1),
				"payment.ultimateDebit.name: expected a string, got a string that is not valid Unicode"},
			{"bytes that are not UTF-8", strings.Replace(whReplace(t, reverseKey, "\"reverse\":\"\xff\""), newKey, `"new":`+array, 1),
				"the body holds bytes that are not UTF-8"},
		} {
			assert.Equal(t, c.want, whRefused(t, c.body).Reason, "%s, depth %d", c.name, depth)
		}
	}
}

// The bytes between the start of the body and the field are other values,
// whatever they hold: brackets and quotes in strings and keys, escapes in
// the keys that are looked for, any white space.
func TestUnparsedWebhook_DeepBodyNamesType_OtherBytes(t *testing.T) {
	array := whDeepArray(maxJSONDepth + 1)
	noise := `"x]}[{\"":"]}[{\\","y":"\"","z":{"q":[{"r":"]"}],"s":null},"n":-1.5e+3,"t":true,"f":false,"l":[]`
	for _, c := range []struct{ name, body, want string }{
		{"noise before payment", strings.Replace(whReplace(t, `"version":1`, `"version":1,`+noise+`,"new2":`+array),
			`"id":"pay"`, `"id":[]`, 1), "payment.id: expected a string, got an array"},
		{"noise before the field", whReplace(t, `"id":"pay"`, noise+`,"id":[]`),
			"payment.id: expected a string, got an array"},
		{"noise after the field", whReplace(t, `"id":"pay"`, `"id":[],`+noise),
			"payment.id: expected a string, got an array"},
		{"escaped key of payment", strings.Replace(whReplace(t, `"payment":`, `"\u0070ay\u006dent":`),
			`"id":"pay"`, `"id":[]`, 1), "payment.id: expected a string, got an array"},
		{"escaped key of the field", whReplace(t, `"id":"pay"`, `"\u0069d":[]`),
			"payment.id: expected a string, got an array"},
		{"white space", whReplace(t, `"id":"pay"`, "\"id\" \t\r\n: \n\t\r [ ]\n"),
			"payment.id: expected a string, got an array"},
		{"white space around the body", " \r\n\t" + strings.Replace(whReplace(t, `"id":"pay"`, `"id":[]`), `}}`, "}} \n", 1),
			"payment.id: expected a string, got an array"},
		{"white space before an object", whReplace(t, `{"name":"PRIVATE"}`, "{ \n\"name\"\t:\r\n { } }"),
			"payment.ultimateDebit.name: expected a string, got an object"},
	} {
		body := strings.Replace(c.body, `"new":42`, `"new":`+array, 1)
		assert.Equal(t, c.want, whRefused(t, body).Reason, "%s", c.name)
	}
}

// A key that is repeated or missing is told as before, in a deep body too:
// the reason is made before any type is named.
func TestUnparsedWebhook_DeepBodyOtherReasons(t *testing.T) {
	for _, depth := range []int{1, maxJSONDepth + 1, 100_000} {
		array := whDeepArray(depth)
		with := func(from, to string) string {
			return strings.Replace(whReplace(t, from, to), `"new":42`, `"new":`+array, 1)
		}
		for _, c := range []struct{ name, body, want string }{
			{"repeated", with(`"id":"pay"`, `"id":[],"id":"pay"`), "payment.id: duplicate field"},
			{"repeated, both deep", with(`"id":"pay"`, `"id":`+array+`,"id":`+array), "payment.id: duplicate field"},
			{"repeated by an escape", with(`"id":"pay"`, `"id":[],"\u0069d":[]`), "payment.id: duplicate field"},
			{"repeated payment", with(`"payment":`, `"payment":`+array+`,"payment":`), "payment: duplicate field"},
			{"missing", with(`"id":"pay",`, ``), "payment.id: missing"},
			{"another case of letters", with(`"id":"pay"`, `"ID":[]`), "payment.id: missing"},
			{"null", with(`"id":"pay"`, `"id":null`), "payment.id: expected a string, got null"},
			{"wrong type", with(`"reverse":false`, `"reverse":"x"`), "payment.reverse: expected a boolean, got a string"},
		} {
			assert.Equal(t, c.want, whRefused(t, c.body).Reason, "%s, depth %d", c.name, depth)
		}
	}
	// The body is an array: never any deeper than that to name.
	assert.Equal(t, "body: expected an object, got an array", whRefused(t, whDeepArray(100_000)).Reason)
}

// referenceSkippedText is skippedText as it was: encoding/json takes every
// level apart, so it gives up on a body nested deeper than it reads. The new
// one must name the same type wherever this one names one.
func referenceSkippedText(body []byte, path []string) string {
	raw := json.RawMessage(body)
	for _, key := range path {
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return "a value of another kind"
		}
		raw = object[key]
	}
	switch raw = bytes.TrimLeft(raw, " \t\r\n"); {
	case bytes.HasPrefix(raw, []byte("[")):
		return "an array"
	case bytes.HasPrefix(raw, []byte("{")):
		return "an object"
	default:
		return "a string"
	}
}

func TestSkippedText(t *testing.T) {
	for _, c := range []struct {
		body string
		path []string
		want string
	}{
		{`[1]`, nil, "an array"},
		{" \t\r\n[1]", nil, "an array"},
		{`{}`, nil, "an object"},
		{`"\ud800"`, nil, "a string"},
		{`{"a":[1]}`, []string{"a"}, "an array"},
		{`{"a":{"b":{}}}`, []string{"a", "b"}, "an object"},
		{`{"a":{"b":"\ud800"}}`, []string{"a", "b"}, "a string"},
		{`{"a":{"b":[]},"c":{"b":{}}}`, []string{"c", "b"}, "an object"},
		{`{ "a" : { "b" : [ ] } }`, []string{"a", "b"}, "an array"},
		{"{\"a\":\r\n\t [1]}", []string{"a"}, "an array"},
		{`{"\u0061":[1]}`, []string{"a"}, "an array"},
		{`{"a":[1],"b":"]}"}`, []string{"b"}, "a string"},
		{`{"a":"\"]}","b":[1]}`, []string{"b"}, "an array"},
		{`{"a":"\\","b":{}}`, []string{"b"}, "an object"},
		{`{"a]":1,"b":[1]}`, []string{"b"}, "an array"},
		// A key that is repeated: the last one, as encoding/json takes it.
		{`{"a":[1],"a":{}}`, []string{"a"}, "an object"},
		{`{"a":{},"a":[1]}`, []string{"a"}, "an array"},
		{`{"a":{"b":[1]},"a":{"b":{}}}`, []string{"a", "b"}, "an object"},
		// Keys that differ only in the case of letters are different keys.
		{`{"a":[1],"A":{}}`, []string{"a"}, "an array"},
		{`{"A":{},"a":[1]}`, []string{"A"}, "an object"},
		{`{"a":{"b":[1]},"A":{"b":{}}}`, []string{"a", "b"}, "an array"},
		{`{"a":{"b":[1],"B":{}}}`, []string{"a", "b"}, "an array"},
		// A key that is not there, or a parent that is not an object. These
		// are not reached from a body eventjson has read; they are as before.
		{`{"a":{}}`, []string{"a", "b"}, "a string"},
		{`{"a":null}`, []string{"a", "b"}, "a string"},
		{`{}`, []string{"a"}, "a string"},
		{`{}`, []string{"a", "b"}, "a value of another kind"},
		{`{"a":[1]}`, []string{"a", "b"}, "a value of another kind"},
		{`{"a":"x"}`, []string{"a", "b"}, "a value of another kind"},
		{`{"a":1}`, []string{"a", "b"}, "a value of another kind"},
		{``, []string{"a"}, "a value of another kind"},
	} {
		assert.Equal(t, c.want, skippedText([]byte(c.body), c.path), "%s %v", c.body, c.path)
		assert.Equal(t, c.want, referenceSkippedText([]byte(c.body), c.path), "reference: %s %v", c.body, c.path)
	}
}

func TestLastMember(t *testing.T) {
	for _, c := range []struct {
		raw, key, want string
		ok             bool
	}{
		{`{"a":1}`, "a", `1`, true},
		{`{"a":1 ,"b":2}`, "a", `1`, true},
		{"{ \"a\" \t:\r\n 1 \n, \"b\" : 2 }", "b", `2`, true},
		{`{"a":"x","b":[1,{"c":"]"}],"d":{}}`, "b", `[1,{"c":"]"}]`, true},
		{`{"a":"x","b":[1,{"c":"]"}],"d":{}}`, "d", `{}`, true},
		{`{"a":"x","b":[1,{"c":"]"}],"d":{}}`, "a", `"x"`, true},
		{`{"a":"\\","b":"\"}{"}`, "b", `"\"}{"`, true},
		{`{"a":true,"b":false,"c":null,"d":-1.5e+3}`, "c", `null`, true},
		{`{"a":true,"b":false,"c":null,"d":-1.5e+3}`, "d", `-1.5e+3`, true},
		{`{"a":1,"a":2}`, "a", `2`, true},
		{`{"a":1}`, "b", ``, true},
		{`{"\u0061\"":1}`, `a"`, `1`, true},
		{`{"a\ud800":1}`, "a\ufffd", `1`, true},
		{`{}`, "a", ``, true},
		{` { } `, "a", ``, true},
		{"\r\n\t {\"a\":[ ]}\n ", "a", `[ ]`, true},
		{`null`, "a", ``, true},
		{" null\n", "a", ``, true},
		{``, "a", ``, false},
		{`[1]`, "a", ``, false},
		{`"a"`, "a", ``, false},
		{`1`, "a", ``, false},
		// Not JSON: no panic, no endless loop, no value.
		{`{`, "a", ``, false},
		{`{"a`, "a", ``, false},
		{`{"a"`, "a", ``, false},
		{`{"a":`, "a", ``, false},
		{`{"a":[`, "a", ``, false},
		{`{"a":"x`, "a", ``, false},
		{`{"a":1`, "a", ``, false},
		{`{"a":1,`, "a", ``, false},
		{`{"a":1 "b":2}`, "a", ``, false},
		{`{a:1}`, "a", ``, false},
		{`{"a"\`, "a", ``, false},
	} {
		got, ok := lastMember([]byte(c.raw), c.key)
		assert.Equal(t, c.ok, ok, "%q %q", c.raw, c.key)
		assert.Equal(t, c.want, string(got), "%q %q", c.raw, c.key)
	}
}

// Past the depth encoding/json reads, the type is still named, at any depth
// and without a stack that grows with it.
func TestSkippedText_Deep(t *testing.T) {
	for _, depth := range []int{maxJSONDepth + 1, 1_000_000} {
		array, object := whDeepArray(depth), whDeepObject(depth)
		for _, c := range []struct {
			body string
			path []string
			want string
		}{
			{`{"a":` + array + `}`, []string{"a"}, "an array"},
			{`{"a":` + object + `}`, []string{"a"}, "an object"},
			{`{"x":` + array + `,"a":"\ud800"}`, []string{"a"}, "a string"},
			{`{"x":` + object + `,"a":{"b":[1]}}`, []string{"a", "b"}, "an array"},
			{`{"a":{"b":{"c":[1]}},"x":` + array + `}`, []string{"a", "b", "c"}, "an array"},
			{`{"a":{"b":` + object + `},"a":{"b":` + array + `}}`, []string{"a", "b"}, "an array"},
			{array, nil, "an array"},
		} {
			got := skippedText([]byte(c.body), c.path)
			assert.Equal(t, c.want, got, "%.40s... %v, depth %d", c.body, c.path, depth)
		}
	}
}

func FuzzSkippedText(f *testing.F) {
	for _, s := range []string{
		`{"a":[1],"a":{}}`, `{"a":{"b":"\ud800"}}`, `{"a":null}`, `{"a":"]}\"","b":[{"c":{}}]}`, `[`, `{"a":`, ``,
		`{"a" : [ ] , "b":{}}`, `{"\u0061":[1]}`, "{\"a\xff\":[1]}", `{"a":1,}`, `{"a"}`, `{,}`,
	} {
		f.Add([]byte(s), "a", "b", uint8(1))
		f.Add([]byte(s), "a", "b", uint8(2))
	}
	f.Fuzz(func(t *testing.T, body []byte, k1, k2 string, n uint8) {
		path := []string{k1, k2}[:n%3]
		got := skippedText(body, path)
		if got == "" {
			t.Fatalf("no text for %q %q", body, path)
		}
		// Past the grammar, the text is not defined; it must only be there.
		if _, ok := eventjson.Read(body); !ok || !json.Valid(body) {
			return
		}
		if want := referenceSkippedText(body, path); got != want {
			t.Fatalf("%q %q: got %q, was %q", body, path, got, want)
		}
	})
}
