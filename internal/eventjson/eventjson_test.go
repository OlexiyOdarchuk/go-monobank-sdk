package eventjson

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBreakingTheGrammarIsUnreadable(t *testing.T) {
	for _, body := range []string{
		``, ` `, `{`, `}`, `{"a"}`, `{"a":}`, `{"a":1,}`, `{,}`, `[1,]`, `[`, `{"a":1} {}`, `{} x`,
		`01`, `-`, `1.`, `.5`, `1e`, `1e+`, `+1`, `NaN`, `tru`, `nul`, `"abc`, `"a` + "\x01" + `"`,
		`"\x"`, `"\u12"`, `"\u12G4"`, `{"a":[1 2]}`, `{"a":{"b" 1}}`, `{"a":[{"b":1]}`,
		`{"a":[[[[` + strings.Repeat("[", 1000) + `]]]]}`,
	} {
		if _, ok := Read([]byte(body)); ok {
			t.Errorf("%q is read", body)
		}
	}
}

func TestGrammarIsAllThatIsChecked(t *testing.T) {
	deep := strings.Repeat(`{"x":[`, 100_000) + `1` + strings.Repeat(`]}`, 100_000)
	for _, junk := range []string{
		`"` + "\xff\xfe" + `"`,
		`"\ud800"`,
		`"\udc00\ud800"`,
		`1e400`,
		`-` + strings.Repeat("9", 400),
		`[` + "\"\xff\"" + `, "\ud800", 1e400]`,
		`{"\ud800":1, "` + "\xff" + `":2}`,
		deep,
	} {
		body := `{"skipped":` + junk + `,"type":"StatementItem","data":{"other":` + junk +
			`,"account":"acc","statementItem":{"deep":` + junk + `,"amount":-5}},"\ud800":` + junk + `}`
		v, ok := Read([]byte(body))
		if !ok {
			t.Errorf("unreadable with %.40q", junk)
			continue
		}
		data := Once(v, "data")
		if Once(v, "type") != "StatementItem" || Once(data, "account") != "acc" {
			t.Errorf("keys not read with %.40q", junk)
		}
		if n, ok := Int64(Once(Once(data, "statementItem"), "amount")); !ok || n != -5 {
			t.Errorf("amount = %d, %t with %.40q", n, ok, junk)
		}
	}
}

func TestStringsThatAreNotUnicodeAreNotStrings(t *testing.T) {
	for body, want := range map[string]any{
		`"ok"`:                      "ok",
		`"a\u0062c\n\"\\\/"`:        "abc\n\"\\/",
		`"\ud83d\ude00"`:            "😀",
		`"` + "\xff" + `"`:          Skipped{},
		`"\ud800"`:                  Skipped{},
		`"\ude00"`:                  Skipped{},
		`"\ud800\u0041"`:            Skipped{},
		`"` + "\xc3\xa9" + `"`:      "é",
		`"` + "\xed\xa0\x80" + `"`:  Skipped{}, // a surrogate in UTF-8
		`{"\ud800":1}`:              Object{{Key: "\uFFFD", Value: json.Number("1")}},
		`{"amo\u0075nt":1}`:         Object{{Key: "amount", Value: json.Number("1")}},
		`[1]`:                       Skipped{},
		`{"a":{"b":{"c":{"d":1}}}}`: nil,
	} {
		v, ok := Read([]byte(body))
		if !ok {
			t.Errorf("%q unreadable", body)
			continue
		}
		if want == nil {
			continue
		}
		if got, wantStr := toString(v), toString(want); got != wantStr {
			t.Errorf("%q = %s, want %s", body, got, wantStr)
		}
	}
	// The fourth level of objects is not read.
	v, _ := Read([]byte(`{"a":{"b":{"c":{"d":1}}}}`))
	if _, ok := Once(Once(Once(v, "a"), "b"), "c").(Skipped); !ok {
		t.Error("the fourth level is read")
	}
}

func toString(v any) string {
	b, _ := json.Marshal(v)
	if _, ok := v.(Skipped); ok {
		return "skipped"
	}

	return string(b)
}

func TestRepeatedKeysAndNumbers(t *testing.T) {
	v, ok := Read([]byte(`{"a":1,"a":2,"b":null,"c":-0,"d":1e2,"e":100.0,"f":9223372036854775808,"g":-9223372036854775808}`))
	if !ok {
		t.Fatal("unreadable")
	}
	if _, found, single := v.(Object).Member("a"); !found || single {
		t.Error("a repeated key is not told apart")
	}
	if Once(v, "a") != nil || Once(v, "b") != nil || Once(v, "zz") != nil {
		t.Error("Once of a repeated, null or absent key is not nil")
	}
	for _, k := range []string{"c", "d", "e", "f"} {
		if _, ok := Int64(Once(v, k)); ok {
			t.Errorf("%s is read as an int64", k)
		}
	}
	if n, ok := Int64(Once(v, "g")); !ok || n != -9223372036854775808 {
		t.Error("the smallest int64 is not read")
	}
	if _, ok := Int64("12"); ok {
		t.Error("a string is read as an int64")
	}
}

func FuzzRead(f *testing.F) {
	for _, s := range []string{`{"type":"StatementItem","data":{"account":"a"}}`, `[1,{"a":"\ud800"}]`, `1e400`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		_, ok := Read(b)
		// Whatever encoding/json accepts follows the grammar.
		if json.Valid(b) && !ok {
			t.Errorf("valid JSON %q is not read", b)
		}
	})
}
