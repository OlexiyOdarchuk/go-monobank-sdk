package lenient

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// holder is how the parsers use Text: as one field among others, which
// must still be read whatever this one holds.
type holder struct {
	V     Text   `json:"v"`
	Other string `json:"other"`
}

func TestText_jsonTypes(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"string", `{"v":"INVALID_IBAN","other":"x"}`, "INVALID_IBAN"},
		{"string of digits", `{"v":"1001","other":"x"}`, "1001"},
		{"empty string", `{"v":"","other":"x"}`, ""},
		{"string with an escaped digit", `{"v":"\u0031001","other":"x"}`, "1001"},
		{"string with an escaped quote", `{"v":"a\"b","other":"x"}`, `a"b`},
		{"string with an escaped newline", `{"v":"a\nb","other":"x"}`, "a\nb"},
		{"string with an escaped backslash", `{"v":"a\\b","other":"x"}`, `a\b`},
		{"string with a surrogate pair", `{"v":"\ud83d\ude00","other":"x"}`, "\U0001F600"},
		{"string that is not ASCII", `{"v":"Помилка","other":"x"}`, "Помилка"},
		{"integer", `{"v":1001,"other":"x"}`, "1001"},
		{"negative integer", `{"v":-5,"other":"x"}`, "-5"},
		{"zero", `{"v":0,"other":"x"}`, "0"},
		{"negative zero", `{"v":-0,"other":"x"}`, "-0"},
		{"integer starting with 9", `{"v":9,"other":"x"}`, "9"},
		{"float", `{"v":1001.5,"other":"x"}`, "1001.5"},
		{"float with a zero fraction", `{"v":1001.0,"other":"x"}`, "1001.0"},
		{"exponent", `{"v":1e3,"other":"x"}`, "1e3"},
		{"exponent with a sign", `{"v":1E+3,"other":"x"}`, "1E+3"},
		{"number with spaces around it", "{\"v\": 1001 ,\"other\":\"x\"}", "1001"},
		{"number after the other field", `{"other":"x","v":1001}`, "1001"},
		{"null", `{"v":null,"other":"x"}`, ""},
		{"object", `{"v":{"id":1},"other":"x"}`, ""},
		{"empty object", `{"v":{},"other":"x"}`, ""},
		{"array", `{"v":[1,2],"other":"x"}`, ""},
		{"empty array", `{"v":[],"other":"x"}`, ""},
		{"true", `{"v":true,"other":"x"}`, ""},
		{"false", `{"v":false,"other":"x"}`, ""},
		{"object before the other field", `{"v":{"id":1},"other":"x"}`, ""},
		{"later value of another type clears it", `{"v":"A","v":[1],"other":"x"}`, ""},
		{"later string replaces it", `{"v":[1],"v":"A","other":"x"}`, "A"},
		{"null after a string clears it", `{"v":"A","v":null,"other":"x"}`, ""},
		{"string after null sets it", `{"v":null,"v":"A","other":"x"}`, "A"},
		{"later number replaces a string", `{"v":"A","v":7,"other":"x"}`, "7"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got holder
			require.NoError(t, json.Unmarshal([]byte(tc.body), &got), "a value of any type is not an error")
			assert.Equal(t, tc.want, string(got.V))
			assert.Equal(t, "x", got.Other, "the other field is read whatever V held")
		})
	}
}

// As an element of a list, one value of another type does not cost the
// others.
func TestText_inAList(t *testing.T) {
	var got []Text
	require.NoError(t, json.Unmarshal([]byte(`["a",1,null,{},"\u0062",[1],true,-2.5]`), &got))
	assert.Equal(t, []Text{"a", "1", "", "", "b", "", "", "-2.5"}, got)
}

// encoding/json never hands over an empty value, so this pins only that
// the decoder itself does not depend on it. It also replaces a value
// left from an earlier call.
func TestText_emptyInput(t *testing.T) {
	c := Text("old")
	require.NoError(t, c.UnmarshalJSON(nil))
	assert.Empty(t, string(c))

	c = Text("old")
	require.NoError(t, c.UnmarshalJSON([]byte{}))
	assert.Empty(t, string(c))
}

// A fragment that is not valid JSON is not a reason to fail either: the
// decoder reads what it can and leaves the rest to the caller's own
// syntax check.
func TestText_neverFails(t *testing.T) {
	for _, data := range []string{`"abc`, `"\u00"`, `-`, `1x`, `{`, `[`, `tru`, ` `, `x`} {
		c := Text("old")
		require.NoError(t, c.UnmarshalJSON([]byte(data)), data)
	}
}

// The rule of #633: an errCode and nothing in the other keys.
func TestRefusal(t *testing.T) {
	for body, want := range map[string]string{
		`{"errCode":"X"}`: "X", `{"errCode":7}`: "7", " {\"ERRCODE\":\" X \"}\n": "X", `{"\u0065rrCode":"X"}`: "X",
		`{"errText":"no","errCode":"X"}`: "X", `{"errCode":"X","errtext":{"uk":"ні"}}`: "X", `{"errCode":"X","list":[]}`: "X",
		`{"errCode":"X","a":null,"b":"","c":{},"d":[ ],"e":" "}`: "X",
		`{"errCode":"X","traceId":"t"}`:                          "X", `{"errCode":"X","trace_id":7}`: "X", `{"Trace-Id":"t","errCode":"X"}`: "X",
		`{"errCode":"X","errCode":"Y"}`: "Y",

		`{"errCode":"X","list":[{}]}`: "X", `{"errCode":"X","list":[null]}`: "X", `{"errCode":"X","o":{"a":null}}`: "X",
		`{"o":{"a":[{"b":[" ",null],"c":""},[[]]]},"errCode":"X"}`: "X", `{"errCode":"X","s":"\u0020\n"}`: "X",
		`{"errCode":"X","list":[null,0]}`: "", `{"errCode":"X","o":{"a":false}}`: "", `{"errCode":"X","o":{"a":{"b":["c"]}}}`: "",
		`{"errCode":"X","o":{"errCode":"Y"}}`: "", `{"errCode":"X","s":" b"}`: "", `{"errCode":"X","s":"\u0062"}`: "",
		`{"errCode":"X","o":{"a":[}}`: "", `{"errCode":"X","o":{"a" null}}`: "", `{"errCode":"X","s":" }`: "",

		`{"errCode":"X","a":0}`: "", `{"errCode":"X","a":false}`: "", `{"errCode":"X","a":"b"}`: "", `{"a":"b","errCode":"X"}`: "",
		`{"errCode":"X","errCode":""}`: "", `{"errCode":""}`: "", `{"errCode":" "}`: "", `{"errCode":null}`: "", `{"errCode":{}}`: "",
		`{"errorCode":"X"}`: "X", `{"errorDescription":"X"}`: "X", `{"errorDescription":"Y","errorCode":"X","traceId":"t","a":[]}`: "X",
		`{"errorCode":"","errCode":"X"}`: "X", `{"errorCode":"X","id":"a"}`: "", `{"id":"a","errorDescription":"X"}`: "",
		`{"errorDescription":7}`: "", `{"errorDescription":" "}`: "", `{"errorCode":"X","errorCode":null}`: "",
		`{"errCode":["X"]}`: "", `{"errCode":true}`: "", `{"errText":"no"}`: "", `{}`: "", ``: "", `null`: "", `"errCode"`: "",
		`[{"errCode":"X"}]`: "", `{"errCode":"X"`: "", `{"errCode":"X"} x`: "", `{"errCode":"X"}{}`: "", `{"errCode" "X"}`: "",
		`{"errCode":"X",}`: "", `{"errCode":"X","list":[}`: "", `<html>`: "",
	} {
		if got := Refusal([]byte(body)); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}

// A nesting that encoding/json does not read is no answer, and must not
// exhaust the stack.
func TestRefusal_depth(t *testing.T) {
	nested := func(n int) string {
		return `{"errCode":"X","list":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}`
	}
	if got := Refusal([]byte(nested(9_000))); got != "X" {
		t.Errorf("9000 lists: got %q", got)
	}
	if got := Refusal([]byte(nested(20_000_000))); got != "" {
		t.Errorf("20 million lists: got %q", got)
	}
}

// A document in an answer is not decoded to see that it is there.
func TestRefusal_longString(t *testing.T) {
	body := []byte(`{"file":"` + strings.Repeat("A", 4<<20) + `"}`)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	Refusal(body)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 1<<20 {
		t.Errorf("%d bytes allocated for a body of 4 MB", got)
	}
}

func TestReadFailure(t *testing.T) {
	for body, want := range map[string]Failure{
		`{"errCode":"X","errText":"no"}`:                         {ErrCode: "X"},
		`{"errorCode":7,"id":"a"}`:                               {ErrorCode: "7"},
		` {"ERRORDESCRIPTION":" no way "} `:                      {ErrorDescription: "no way"},
		`{"errCode":"a","errorCode":"b","errorDescription":"c"}`: {"a", "b", "c"},
		`{"errCode":" ","errorCode":null,"errorDescription":""}`: {},
		`{"errCode":{},"errorCode":[],"errorDescription":true}`:  {},
		`{"errorDescription":7}`:                                 {}, // no text, as in monobank.APIError
		`{"o":{"errorCode":"X"}}`:                                {}, `[{"errorCode":"X"}]`: {}, `"errorCode"`: {}, ``: {}, `null`: {},
		`{"errorCode":"X"`: {}, `{"errorCode":"X"} x`: {}, `<html>`: {},
	} {
		if got := ReadFailure([]byte(body)); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}

func TestFailure_First(t *testing.T) {
	for f, want := range map[Failure][2]string{
		{}:                                      {"", ""},
		{"a", "b", "c"}:                         {"errCode", "a"},
		{ErrorCode: "b", ErrorDescription: "c"}: {"errorCode", "b"},
		{ErrorDescription: "c"}:                 {"errorDescription", "c"},
	} {
		if name, value := f.First(); [2]string{name, value} != want {
			t.Errorf("%q: got %q %q, want %q", f, name, value, want)
		}
	}
}
