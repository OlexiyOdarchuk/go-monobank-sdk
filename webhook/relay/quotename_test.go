package relay

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rule of quoteName: the name is cut to 64 characters, written as a JSON
// string by encoding/json (HTML escaping off), and then DEL (U+007F) and the
// C1 controls (U+0080 to U+009F, NEL U+0085 among them) are written as
// \u007f, \u0080 ... \u009f: lowercase hex, four digits. The text stays one
// valid JSON string on one line, and reads back as the cut name.
//
// The wants below are written from that rule, not taken from the output.
func TestQuoteName(t *testing.T) {
	for _, tt := range []struct {
		test, name, want string
	}{
		{"empty", "", `""`},
		{"plain", "Admin", `"Admin"`},
		{"quote and backslash", `a"b\c`, `"a\"b\\c"`},
		{"short escapes", "\b\f\n\r\t", `"\b\f\n\r\t"`},
		{"control below space", "\x01\x1f", `"\u0001\u001f"`},
		{"NUL", "a\x00b", `"a\u0000b"`},
		{"line and paragraph separators", "\u2028\u2029", `"\u2028\u2029"`},
		{"less-than sign stays", "<a>&'/", `"<a>&'/"`},

		{"DEL", "\u007f", `"\u007f"`},
		{"DEL between letters", "a\u007fb", `"a\u007fb"`},
		{"NEL", "\u0085", `"\u0085"`},
		{"first C1 control", "\u0080", `"\u0080"`},
		{"last C1 control", "\u009f", `"\u009f"`},
		{"lowercase hex letters", "\u008a\u008f\u009a\u009f", `"\u008a\u008f\u009a\u009f"`},
		{"all of them with quote and backslash", "\u007f\u0085\"\\\u0085", `"\u007f\u0085\"\\\u0085"`},

		{"character before DEL stays", "~", `"~"`},
		{"character after DEL is the first C1", "\u007e\u007f\u0080", `"~\u007f\u0080"`},
		{"no-break space after the C1 range stays", "\u00a0", "\"\u00a0\""},
		{"last Latin-1 character stays", "\u00ff", "\"\u00ff\""},
		{"zero width space stays", "\u200b", "\"\u200b\""},
		{"DEL, C1 and zero width space", "\u007f\u0080\u0085\u009f\u200b", "\"\\u007f\\u0080\\u0085\\u009f\u200b\""},

		{"Ukrainian", "Вікторія Їжак", `"Вікторія Їжак"`},
		{"emoji", "жук 🐞", `"жук 🐞"`},
		{"Ukrainian with a C1 control", "Ї\u0085ж", "\"Ї\\u0085ж\""},

		{"invalid UTF-8 becomes U+FFFD", "a\xff\xfe", `"a\ufffd\ufffd"`},
		{"a lone continuation byte is not a C1 control", "\x85", `"\ufffd"`},
		{"a lone lead byte of a C1 control is not one", "a\xc2", `"a\ufffd"`},
		{"valid U+FFFD", "\ufffd", "\"\ufffd\""},
	} {
		t.Run(tt.test, func(t *testing.T) {
			assert.Equal(t, tt.want, quoteName(tt.name))
		})
	}
}

// Every C1 control, one by one, and DEL: the escape is \u followed by four
// lowercase hex digits, in a text that reads back as the control itself.
func TestQuoteNameEscapesEachC1ControlAndDEL(t *testing.T) {
	controls := []rune{0x7f}
	for r := rune(0x80); r <= 0x9f; r++ {
		controls = append(controls, r)
	}
	require.Len(t, controls, 33) // DEL and the 32 of U+0080 to U+009F
	for _, r := range controls {
		t.Run(fmt.Sprintf("U+%04X", r), func(t *testing.T) {
			quoted := quoteName(string(r))
			assert.Equal(t, fmt.Sprintf(`"\u00%02x"`, r), quoted)
			assert.NotContains(t, quoted, string(r), "the control is not left raw")
			var got string
			require.NoError(t, json.Unmarshal([]byte(quoted), &got))
			assert.Equal(t, string(r), got)
		})
	}
}

// The cut counts characters, not bytes, and is made before escaping, so a
// name that is all escapes is cut to 64 of them.
func TestQuoteNameCutCountsCharacters(t *testing.T) {
	for _, tt := range []struct {
		test, name, want string
	}{
		{"64 letters", strings.Repeat("ж", 64), `"` + strings.Repeat("ж", 64) + `"`},
		{"65 letters", strings.Repeat("ж", 65), `"` + strings.Repeat("ж", 64) + `"`},
		{"64 emoji of four bytes", strings.Repeat("🐞", 64), `"` + strings.Repeat("🐞", 64) + `"`},
		{"65 emoji", strings.Repeat("🐞", 65), `"` + strings.Repeat("🐞", 64) + `"`},
		{"63 letters", strings.Repeat("a", 63), `"` + strings.Repeat("a", 63) + `"`},
		{"64 C1 controls", strings.Repeat("\u0085", 64), `"` + strings.Repeat(`\u0085`, 64) + `"`},
		{"65 C1 controls", strings.Repeat("\u0085", 65), `"` + strings.Repeat(`\u0085`, 64) + `"`},
		{"65 DEL", strings.Repeat("\u007f", 65), `"` + strings.Repeat(`\u007f`, 64) + `"`},
		{
			"the 64th character is a C1 control",
			strings.Repeat("a", 63) + "\u0085" + "b",
			`"` + strings.Repeat("a", 63) + `\u0085"`,
		},
		{
			"the 65th character is a C1 control",
			strings.Repeat("a", 64) + "\u0085",
			`"` + strings.Repeat("a", 64) + `"`,
		},
		{
			"the 64th character is DEL",
			strings.Repeat("a", 63) + "\u007f" + "\u0085",
			`"` + strings.Repeat("a", 63) + `\u007f"`,
		},
		{
			"cut of a name with a mixed tail",
			strings.Repeat("a", 62) + "\u2028\u0099\u0099",
			`"` + strings.Repeat("a", 62) + `\u2028\u0099"`,
		},
		{"64 invalid bytes", strings.Repeat("\xff", 64), `"` + strings.Repeat(`\ufffd`, 64) + `"`},
		{"64 invalid bytes and one more", strings.Repeat("\xff", 65), `"` + strings.Repeat("\ufffd", 64) + `"`},
	} {
		t.Run(tt.test, func(t *testing.T) {
			assert.Equal(t, tt.want, quoteName(tt.name))
		})
	}
}

// Walks every rune. The text of a name of one character is that character
// between quotes, unless the rule escapes it; either way the text reads back
// as the character, and none of the characters the rule escapes is left raw.
func TestQuoteNameOneCharacterEveryRune(t *testing.T) {
	rawControl := func(r rune) bool {
		return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x2028 || r == 0x2029
	}
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue // a surrogate is not a character of a UTF-8 string
		}
		s := string(r)
		quoted := quoteName(s)
		if quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
			t.Fatalf("U+%04X: %q is not quoted", r, quoted)
		}
		inner := quoted[1 : len(quoted)-1]
		if !rawControl(r) && r != '"' && r != '\\' {
			if inner != s {
				t.Fatalf("U+%04X: %q, want the character as it is", r, quoted)
			}

			continue
		}
		if strings.ContainsFunc(quoted, rawControl) {
			t.Fatalf("U+%04X: %q holds a control character or separator raw", r, quoted)
		}
		var got string
		if err := json.Unmarshal([]byte(quoted), &got); err != nil || got != s {
			t.Fatalf("U+%04X: %q reads back as %q (%v)", r, quoted, got, err)
		}
	}
}

// addedEscapes are the characters the rule writes as \u escapes on top of what
// encoding/json escapes.
var addedEscapes = regexp.MustCompile("[\u007f\u0080-\u009f]")

// referenceQuote writes the rule another way: the cut and encoding/json's
// text, then a regular expression over the characters the rule adds.
func referenceQuote(name string) string {
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(name); err != nil {
		panic(err)
	}
	text := strings.TrimSuffix(b.String(), "\n")

	return addedEscapes.ReplaceAllStringFunc(text, func(c string) string {
		r, _ := utf8.DecodeRuneInString(c)

		return fmt.Sprintf(`\u%04x`, r)
	})
}

// checkQuoteName holds for any name: one JSON string, on one line, that
// reads back as the name cut to 64 characters (an invalid byte is read as
// U+FFFD), with none of the characters the rule escapes left raw.
func checkQuoteName(t testing.TB, name string) {
	t.Helper()
	quoted := quoteName(name)
	if !utf8.ValidString(quoted) {
		t.Fatalf("%q: %q is not valid UTF-8", name, quoted)
	}
	if len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
		t.Fatalf("%q: %q is not quoted", name, quoted)
	}
	var got string
	if err := json.Unmarshal([]byte(quoted), &got); err != nil {
		t.Fatalf("%q: %q is not a JSON string: %v", name, quoted, err)
	}
	r := []rune(name)
	if want := string(r[:min(len(r), maxQuotedName)]); got != want {
		t.Fatalf("%q: %q reads back as %q, want %q", name, quoted, got, want)
	}
	if i := strings.IndexFunc(quoted, func(r rune) bool {
		return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x2028 || r == 0x2029
	}); i >= 0 {
		t.Fatalf("%q: %q has a control character or separator raw at byte %d", name, quoted, i)
	}
	if want := referenceQuote(name); quoted != want {
		t.Fatalf("%q: %q, the reference gives %q", name, quoted, want)
	}
}

// A fixed list that covers each kind of character, joined in many ways, so
// that "go test" checks the property without the fuzzer.
func TestQuoteNameReadsBackAsTheCutName(t *testing.T) {
	pieces := []string{
		"", "a", "Ж", "🐞", "\ufffd", "\xff", "\xc2", "\x85", `"`, `\`, "<", "&", "\u0000", "\u0001", "\u001f", "\u007f", "\u0080",
		"\u0085", "\u009f", "\u00a0", "\u2028", "\u2029", "\u200b",
	}
	for _, a := range pieces {
		for _, b := range pieces {
			for _, c := range pieces {
				checkQuoteName(t, a+b+c)
				checkQuoteName(t, strings.Repeat(a, 30)+b+strings.Repeat(c, 40))
			}
		}
	}
}

func FuzzQuoteName(f *testing.F) {
	for _, s := range []string{
		"", "admin", "a\"b\x01", "\\", "\u2028<\u007f", strings.Repeat("ж", 65),
		"\u007f", "\u0080\u0085\u009f", strings.Repeat("a", 63) + "\u0085b", "\xff\xc2\x85", "\x85", "жук 🐞",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		checkQuoteName(t, name)
	})
}
