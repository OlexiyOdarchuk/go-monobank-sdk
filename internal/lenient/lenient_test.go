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
	for body, want := range map[string]bool{
		`{"errCode":"X"}`: true, `{"errCode":7}`: true, " {\"ERRCODE\":\" X \"}\n": true, `{"\u0065rrCode":"X"}`: true,
		`{"errText":"no","errCode":"X"}`: true, `{"errCode":"X","errtext":{"uk":"ні"}}`: true, `{"errCode":"X","list":[]}`: true,
		`{"errCode":"X","a":null,"b":"","c":{},"d":[ ],"e":" "}`: true,
		`{"errCode":"X","traceId":"t"}`:                          true, `{"errCode":"X","trace_id":7}`: true, `{"Trace-Id":"t","errCode":"X"}`: true,
		`{"errCode":"X","errCode":"Y"}`: true,

		`{"errCode":"X","list":[{}]}`: true, `{"errCode":"X","list":[null]}`: true, `{"errCode":"X","o":{"a":null}}`: true,
		`{"o":{"a":[{"b":[" ",null],"c":""},[[]]]},"errCode":"X"}`: true, `{"errCode":"X","s":"\u0020\n"}`: true,
		`{"errCode":"X","list":[null,0]}`: false, `{"errCode":"X","o":{"a":false}}`: false, `{"errCode":"X","o":{"a":{"b":["c"]}}}`: false,
		`{"errCode":"X","o":{"errCode":"Y"}}`: false, `{"errCode":"X","s":" b"}`: false, `{"errCode":"X","s":"\u0062"}`: false,
		`{"errCode":"X","o":{"a":[}}`: false, `{"errCode":"X","o":{"a" null}}`: false, `{"errCode":"X","s":" }`: false,

		`{"errCode":"X","a":0}`: false, `{"errCode":"X","a":false}`: false, `{"errCode":"X","a":"b"}`: false, `{"a":"b","errCode":"X"}`: false,
		`{"errCode":"X","errCode":""}`: true, `{"errCode":"X","errCode":null}`: true, `{"errCode":null,"errCode":""}`: false, `{"errCode":""}`: false, `{"errCode":" "}`: false, `{"errCode":null}`: false, `{"errCode":{}}`: false,
		`{"errorCode":"X"}`: true, `{"errorDescription":"X"}`: true, `{"errorDescription":"Y","errorCode":"X","traceId":"t","a":[]}`: true,
		`{"errorCode":"","errCode":"X"}`: true, `{"errorCode":"X","id":"a"}`: false, `{"id":"a","errorDescription":"X"}`: false,
		`{"errorDescription":7}`: true, `{"errorDescription":" "}`: false, `{"errorCode":"X","errorCode":null}`: true,
		`{"errCode":["X"]}`: true, `{"errCode":true}`: true, `{"errCode":false}`: false, `{"errCode":[{"a":" "}]}`: false, `{"errText":"no"}`: false, `{}`: false, ``: false, `null`: false, `"errCode"`: false,
		`[{"errCode":"X"}]`: false, `{"errCode":"X"`: false, `{"errCode":"X"} x`: false, `{"errCode":"X"}{}`: false, `{"errCode" "X"}`: false,
		`{"errCode":"X",}`: false, `{"errCode":"X","list":[}`: false, `<html>`: false,
	} {
		if got := Refusal([]byte(body)); got != want {
			t.Errorf("%s: got %v, want %v", body, got, want)
		}
	}
}

// The rule of #711 for the answers about an invoice.
func TestCodeWithout(t *testing.T) {
	for body, want := range map[string]bool{
		`{"errCode":"X"}`: true, `{"a":{"id":"i"},"ERRCODE":0}`: true, `{"errCode":true,"a":1}`: true, `{"errCode":"X","id":null}`: true,
		`{"ID":" ","errCode":"X"}`: true, `{"errCode":"X","id":[{}]}`: true, `{"errCode":"X","a":1,"a":2}`: true,
		`{"errCode":"X","id":"i"}`: false, `{"errCode":"X","Id":"i"}`: false, `{"errCode":"X","id":0}`: false, `{"errCode":"X","id":{"a":1}}`: false,
		`{"errCode":"X","id":"","id":""}`: false, `{"errCode":"X","id":"","id":"i"}`: false,
		`{"errCode":"X","errCode":""}`: false, `{"errCode":"","errcode":"X"}`: false, `{"errCode":""}`: false, `{"a":1}`: false, `{"errorCode":"X"}`: false,
		`{"errCode":"X"`: false, `{"errCode":"X"} {}`: false, `[{"errCode":"X"}]`: false, `null`: false, ``: false,
	} {
		assert.Equal(t, want, CodeWithout([]byte(body), "id"), body)
	}
}

func TestRefusal_moreNames(t *testing.T) {
	for body, want := range map[string]bool{
		`{"errCode":"X","message":"m"}`: true, `{"Message":{"a":1},"errCode":"X","errCode":"Y"}`: true,
		`{"errCode":"X","message":"m","a":1}`: false, `{"message":"m"}`: false,
	} {
		assert.Equal(t, want, Refusal([]byte(body), "message"), body)
		assert.False(t, Refusal([]byte(body)), body)
	}
}

// A nesting that encoding/json does not read is no answer, and must not
// exhaust the stack.
func TestRefusal_depth(t *testing.T) {
	nested := func(n int) string {
		return `{"errCode":"X","list":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}`
	}
	if got := Refusal([]byte(nested(9_000))); !got {
		t.Errorf("9000 lists: got %v", got)
	}
	if got := Refusal([]byte(nested(20_000_000))); got {
		t.Errorf("20 million lists: got %v", got)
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
	text := func(s string) Field { return Field{Text: s, Set: true} }
	unread := Field{Set: true}
	for body, want := range map[string]Failure{
		`{"errCode":"X","errText":"no"}`:                                  {ErrCode: text("X")},
		`{"errorCode":7,"id":"a"}`:                                        {ErrorCode: text("7")},
		` {"ERRORDESCRIPTION":" no way "} `:                               {ErrorDescription: text(" no way ")},
		`{"errCode":"a","errorCode":"b","errorDescription":"c"}`:          {text("a"), text("b"), text("c")},
		`{"errCode":" ","errorCode":null,"errorDescription":""}`:          {},
		`{"errCode":{},"errorCode":[],"errorDescription":false}`:          {},
		`{"errCode":[null,[]," "],"errorCode":{"a":{"b":false}}}`:         {},
		`{"errCode":true,"errorCode":[0],"errorDescription":{"a":["x"]}}`: {unread, unread, unread},
		`{"errCode":0,"errorCode":-0.0,"errorDescription":1e3}`:           {text("0"), text("-0.0"), text("1e3")},
		`{"errCode":"a","ERRCODE":null,"errorCode":true,"errorCode":"b"}`: {ErrCode: text("a"), ErrorCode: text("b")},
		`{"o":{"errorCode":"X"}}`:                                         {}, `[{"errorCode":"X"}]`: {}, `"errorCode"`: {}, ``: {}, `null`: {},
		`{"errorCode":"X"`: {}, `{"errorCode":"X"} x`: {}, `<html>`: {},
	} {
		if got := ReadFailure([]byte(body)); got != want {
			t.Errorf("%s: got %+v, want %+v", body, got, want)
		}
	}
}

func TestFailure_String(t *testing.T) {
	for body, want := range map[string]string{
		`{}`: "",
		`{"errCode":"a","errorCode":"b","errorDescription":"c"}`: "errorCode b",
		`{"errCode":"a","errorDescription":"c"}`:                 "errCode a",
		`{"errorCode":" ","errorDescription":" c\nd "}`:          `errorDescription c\nd`,
		`{"errorCode":["s3cret"],"errorDescription":7}`:          "errorDescription 7",
		`{"errCode":["s3cret"],"errorCode":null}`:                "errCode",
		`{"errCode":true,"errorCode":true}`:                      "errorCode",
	} {
		if got := ReadFailure([]byte(body)).String(); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}
