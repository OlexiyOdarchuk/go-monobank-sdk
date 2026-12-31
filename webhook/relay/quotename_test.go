package relay

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
)

// The rule of quoteName: the name is cut to 64 characters, written as a JSON
// string by encoding/json (HTML escaping off), and then every character that
// banktext.IsHidden names and that is still raw is written as a JSON escape:
// \uXXXX, lowercase hex, four digits, and a character above U+FFFF as a
// lowercase surrogate pair (U+E0001 is \udb40\udc01). The set is banktext's,
// agreed with monobank-rs (monobank-rs#362, #368). The text stays one valid
// JSON string on one line, and reads back as the cut name.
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
		{"no-break space stays", "5\u00a0000", "\"5\u00a0000\""},
		{"DEL, C1 and zero width space", "\u007f\u0080\u0085\u009f\u200b", `"\u007f\u0080\u0085\u009f\u200b"`},

		{"zero width space", "\u200b", `"\u200b"`},
		{"zero width space between letters", "a\u200bb", `"a\u200bb"`},
		{"zero width joiner in an emoji sequence", "👩\u200d💻", `"👩\u200d💻"`},
		{"left-to-right and right-to-left marks", "\u200e\u200f", `"\u200e\u200f"`},
		{"right-to-left override", "a\u202eb", `"a\u202eb"`},
		{"bidirectional embeddings and overrides", "\u202a\u202b\u202c\u202d\u202e", `"\u202a\u202b\u202c\u202d\u202e"`},
		{"bidirectional isolates", "\u2066\u2067\u2068\u2069", `"\u2066\u2067\u2068\u2069"`},
		{"byte order mark", "\ufeffa", `"\ufeffa"`},
		{"soft hyphen", "a\u00adb", `"a\u00adb"`},
		{"combining grapheme joiner", "\u034f", `"\u034f"`},
		{"Arabic letter mark", "\u061c", `"\u061c"`},
		{"Hangul fillers", "\u115f\u1160\u3164\uffa0", `"\u115f\u1160\u3164\uffa0"`},
		{"Khmer inherent vowels", "\u17b4\u17b5", `"\u17b4\u17b5"`},
		{"Mongolian variation selectors", "\u180b\u180c\u180d\u180e\u180f", `"\u180b\u180c\u180d\u180e\u180f"`},
		{"word joiner and invisible operators", "\u2060\u2061\u2062\u2063\u2064", `"\u2060\u2061\u2062\u2063\u2064"`},
		{"deprecated format controls", "\u206a\u206f", `"\u206a\u206f"`},
		{"variation selector after a heart", "❤\ufe0f", `"❤\ufe0f"`},
		{"specials block, first to last of the run", "\ufff0\ufff8", `"\ufff0\ufff8"`},
		{"interlinear annotation characters", "a\ufff9b\ufffac\ufffb", `"a\ufff9b\ufffac\ufffb"`},
		{"object replacement character after the annotation characters", "\ufffc", "\"\ufffc\""},
		{"line and paragraph separators and a hidden character", "\u2028\u200b\u2029", `"\u2028\u200b\u2029"`},

		{"Duployan format controls", "\U0001bca0\U0001bca3", `"\ud82f\udca0\ud82f\udca3"`},
		{"musical symbol format controls", "\U0001d173\U0001d17a", `"\ud834\udd73\ud834\udd7a"`},
		{"tag character, the first of plane 14", "\U000e0001", `"\udb40\udc01"`},
		{"tag Latin capital letter A", "\U000e0041", `"\udb40\udc41"`},
		{"variation selector supplement", "\U000e0100\U000e01ef", `"\udb40\udd00\udb40\uddef"`},
		{"the last of plane 14 block", "\U000e0fff", `"\udb43\udfff"`},
		{"surrogate pair between letters", "a\U000e0001b", `"a\udb40\udc01b"`},
		{"surrogate pair and a BMP escape", "\U000e0001\u200b", `"\udb40\udc01\u200b"`},

		{"a backslash before a hidden character", "\\\u200b", `"\\\u200b"`},
		{"text that spells an escape stays text", `\u200b`, `"\\u200b"`},
		{"text that spells a surrogate pair stays text", `\udb40\udc01`, `"\\udb40\\udc01"`},
		{"quote around a hidden character", "\"\u200b\"", `"\"\u200b\""`},
		{"less-than sign and a hidden character", "<\u200b>", `"<\u200b>"`},

		{"before the zero width characters", "\u200a", "\"\u200a\""}, // hair space
		{"after the directional marks", "\u2010", "\"\u2010\""},
		{"before the bidirectional embeddings", "\u2027", "\"\u2027\""},
		{"after the bidirectional controls", "\u202f", "\"\u202f\""}, // narrow no-break space
		{"after the invisible operators and isolates", "\u2070", "\"\u2070\""},
		{"before the variation selectors", "\ufdff", "\"\ufdff\""},
		{"after the variation selectors", "\ufe10", "\"\ufe10\""},
		{"before the byte order mark", "\ufefe", "\"\ufefe\""},
		{"after the byte order mark", "\uff00", "\"\uff00\""},
		{"after the specials run", "\ufffc\ufffd", "\"\ufffc\ufffd\""},
		{"before plane 14", "\U000dffff", "\"\U000dffff\""},
		{"after plane 14 block", "\U000e1000", "\"\U000e1000\""},
		{"Ukrainian apostrophe", "п’ять", "\"п’ять\""},

		{"Ukrainian", "Вікторія Їжак", `"Вікторія Їжак"`},
		{"emoji", "жук 🐞", `"жук 🐞"`},
		{"Ukrainian with a C1 control", "Ї\u0085ж", "\"Ї\\u0085ж\""},
		{"Ukrainian with a hidden character", "Ї\u200bж", "\"Ї\\u200bж\""},
		{"emoji with a variation selector", "🐞\ufe0f", "\"🐞\\ufe0f\""},

		// Go 1.26 escapes invalid bytes as \ufffd. Go 1.27 writes U+FFFD directly.
		{"invalid UTF-8 becomes U+FFFD", "a\xff\xfe", quoteNameByEncodingJSON("a\xff\xfe")},
		{"a lone continuation byte is not a C1 control", "\x85", quoteNameByEncodingJSON("\x85")},
		{"a lone lead byte of a C1 control is not one", "a\xc2", quoteNameByEncodingJSON("a\xc2")},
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
		{"64 zero width spaces", strings.Repeat("\u200b", 64), `"` + strings.Repeat(`\u200b`, 64) + `"`},
		{"65 zero width spaces", strings.Repeat("\u200b", 65), `"` + strings.Repeat(`\u200b`, 64) + `"`},
		{"65 right-to-left overrides", strings.Repeat("\u202e", 65), `"` + strings.Repeat(`\u202e`, 64) + `"`},
		{
			"the 64th character is a zero width space",
			strings.Repeat("a", 63) + "\u200b" + "b",
			`"` + strings.Repeat("a", 63) + `\u200b"`,
		},
		{
			"the 65th character is a zero width space",
			strings.Repeat("a", 64) + "\u200b",
			`"` + strings.Repeat("a", 64) + `"`,
		},
		{
			"the 64th character is a tag character, a surrogate pair is one character",
			strings.Repeat("a", 63) + "\U000e0001" + "b",
			`"` + strings.Repeat("a", 63) + `\udb40\udc01"`,
		},
		{
			"the 65th character is a tag character",
			strings.Repeat("a", 64) + "\U000e0001",
			`"` + strings.Repeat("a", 64) + `"`,
		},
		{"64 tag characters", strings.Repeat("\U000e0001", 64), `"` + strings.Repeat(`\udb40\udc01`, 64) + `"`},
		{"65 tag characters", strings.Repeat("\U000e0001", 65), `"` + strings.Repeat(`\udb40\udc01`, 64) + `"`},
		{
			"the cut falls after a surrogate pair of a pair-heavy name",
			strings.Repeat("\U0001d173", 40) + strings.Repeat("\U000e0fff", 40),
			`"` + strings.Repeat(`\ud834\udd73`, 40) + strings.Repeat(`\udb43\udfff`, 24) + `"`,
		},
		{
			"cut of a name with hidden characters in the tail",
			strings.Repeat("ж", 62) + "\u200b\u202e\u2060",
			`"` + strings.Repeat("ж", 62) + `\u200b\u202e"`,
		},
		{
			"64 characters of more than 64 bytes are not cut",
			"ж" + strings.Repeat("\xff", 63),
			quoteNameByEncodingJSON("ж" + strings.Repeat("\xff", 63)),
		},
		{
			"64 characters of more than 64 bytes, the last one an invalid byte",
			strings.Repeat("ж", 63) + "\xff",
			quoteNameByEncodingJSON(strings.Repeat("ж", 63) + "\xff"),
		},
		{"64 invalid bytes", strings.Repeat("\xff", 64), quoteNameByEncodingJSON(strings.Repeat("\xff", 64))},
		{"64 invalid bytes and one more", strings.Repeat("\xff", 65), `"` + strings.Repeat("\ufffd", 64) + `"`},
	} {
		t.Run(tt.test, func(t *testing.T) {
			assert.Equal(t, tt.want, quoteName(tt.name))
		})
	}
}

// hiddenRanges is the set, as the issue lists it (agreed with monobank-rs),
// written here without banktext so that the two are compared.
var hiddenRanges = []struct {
	name   string
	lo, hi rune
}{
	{"C0 controls", 0x00, 0x1f},
	{"DEL and C1 controls", 0x7f, 0x9f},
	{"soft hyphen", 0x00ad, 0x00ad},
	{"combining grapheme joiner", 0x034f, 0x034f},
	{"Arabic letter mark", 0x061c, 0x061c},
	{"Hangul fillers", 0x115f, 0x1160},
	{"Khmer inherent vowels", 0x17b4, 0x17b5},
	{"Mongolian variation selectors", 0x180b, 0x180f},
	{"zero width characters and directional marks", 0x200b, 0x200f},
	{"line and paragraph separators", 0x2028, 0x2029},
	{"bidirectional embeddings and overrides", 0x202a, 0x202e},
	{"word joiner, invisible operators, isolates", 0x2060, 0x206f},
	{"Hangul filler", 0x3164, 0x3164},
	{"variation selectors", 0xfe00, 0xfe0f},
	{"byte order mark", 0xfeff, 0xfeff},
	{"halfwidth Hangul filler", 0xffa0, 0xffa0},
	{"the specials block, before the annotation characters", 0xfff0, 0xfff8},
	{"interlinear annotation characters", 0xfff9, 0xfffb},
	{"Duployan format controls", 0x1bca0, 0x1bca3},
	{"musical symbol format controls", 0x1d173, 0x1d17a},
	{"tag characters and variation selectors supplement", 0xe0000, 0xe0fff},
}

func inHiddenRanges(r rune) bool {
	for _, h := range hiddenRanges {
		if h.lo <= r && r <= h.hi {
			return true
		}
	}

	return false
}

// jsonEscape writes r as the rule says, by hand: \uXXXX, lowercase hex, and
// above U+FFFF a pair of surrogates computed from the definition in RFC 8259
// section 7 (subtract 0x10000; the high ten bits go after 0xD800, the low ten
// after 0xDC00).
func jsonEscape(r rune) string {
	if r < 0x10000 {
		return hexEscape(r)
	}
	v := r - 0x10000

	return hexEscape(0xd800+(v>>10)) + hexEscape(0xdc00+(v&0x3ff))
}

func hexEscape(unit rune) string {
	const digits = "0123456789abcdef"

	return string([]byte{'\\', 'u', digits[unit>>12&15], digits[unit>>8&15], digits[unit>>4&15], digits[unit&15]})
}

// Each range of the set, at both ends and just outside them: the characters
// in it come out escaped, the ones next to it as they are.
func TestQuoteNameEscapesEachRangeOfTheSetAtItsEdges(t *testing.T) {
	for _, h := range hiddenRanges {
		t.Run(h.name, func(t *testing.T) {
			inside := []rune{h.lo, h.hi}
			if h.hi-h.lo > 1 {
				inside = append(inside, h.lo+1, h.hi-1, h.lo+(h.hi-h.lo)/2)
			}
			for _, r := range inside {
				want := `"` + jsonEscape(r) + `"`
				if r < 0x20 || r == 0x2028 || r == 0x2029 { // encoding/json writes these itself
					want = quoteNameByEncodingJSON(string(r))
				}
				assert.Equal(t, want, quoteName(string(r)), "U+%04X", r)
				assert.Equal(t, `"a`+strings.Trim(want, `"`)+`b"`, quoteName("a"+string(r)+"b"), "U+%04X between letters", r)
			}
			for _, r := range []rune{h.lo - 1, h.hi + 1} {
				if r < 0 || inHiddenRanges(r) {
					continue // next to another range
				}
				assert.Equal(t, `"`+string(r)+`"`, quoteName(string(r)), "U+%04X is outside the set", r)
			}
		})
	}
}

// quoteNameByEncodingJSON is what encoding/json makes of a name with HTML
// escaping off, which is what quoteName starts from.
func quoteNameByEncodingJSON(name string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(name); err != nil {
		panic(err)
	}

	return strings.TrimSuffix(b.String(), "\n")
}

// Walks every Unicode scalar value (all but the surrogates). A name of one
// character comes out as encoding/json writes it, which is also what main did
// except for DEL and the C1 controls, unless banktext.IsHidden is true for the
// character and encoding/json left it raw: then it is the escape. So the
// characters quoteName escapes are exactly the ones of banktext's set, and
// the two cannot drift apart. Each result reads back as the character.
func TestQuoteNameEveryScalarValue(t *testing.T) {
	if testing.Short() {
		t.Skip("a pure function; the goroutines only split the work")
	}
	// In parts, side by side: one walk took a third of the package's time.
	const part = (utf8.MaxRune + 1) / 16
	var escaped atomic.Int64
	t.Run("parts", func(t *testing.T) {
		for first := rune(0); first <= utf8.MaxRune; first += part {
			t.Run(fmt.Sprintf("from U+%04X", first), func(t *testing.T) {
				t.Parallel()
				for r := first; r < first+part; r++ {
					if checkQuotedRune(t, r) {
						escaped.Add(1)
					}
				}
			})
		}
	})
	// A floor, so that a walk that escapes nothing cannot pass: the set has
	// 4244 characters, 34 of which encoding/json escapes itself.
	assert.GreaterOrEqual(t, escaped.Load(), int64(4244-34))
}

// checkQuotedRune checks the name that is r alone, and says whether
// encoding/json leaves r raw and quoteName has to escape it.
func checkQuotedRune(t *testing.T, r rune) (escaped bool) {
	t.Helper()
	if !utf8.ValidRune(r) {
		return false // a surrogate is not a character of a UTF-8 string
	}
	s := string(r)
	got := quoteName(s)
	want := quoteNameByEncodingJSON(s)
	if banktext.IsHidden(r) && want == `"`+s+`"` {
		want = `"` + jsonEscape(r) + `"`
		escaped = true
	}
	if got != want {
		t.Fatalf("U+%04X: %q, want %q", r, got, want)
	}
	var back string
	if err := json.Unmarshal([]byte(got), &back); err != nil || back != s {
		t.Fatalf("U+%04X: %q reads back as %q (%v)", r, got, back, err)
	}

	return escaped
}

// The independent list of the set agrees with banktext's, character by
// character.
func TestQuoteNameSetMatchesTheIssueList(t *testing.T) {
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		if inHiddenRanges(r) != banktext.IsHidden(r) {
			t.Fatalf("U+%04X: the list says %v, banktext.IsHidden %v", r, inHiddenRanges(r), banktext.IsHidden(r))
		}
	}
}

// referenceQuote writes the rule another way: the cut and encoding/json's
// text, then every raw character of the set as the escape that jsonEscape
// writes by hand.
func referenceQuote(name string) string {
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	var out strings.Builder
	for _, r := range quoteNameByEncodingJSON(name) {
		if banktext.IsHidden(r) {
			out.WriteString(jsonEscape(r))
		} else {
			out.WriteRune(r)
		}
	}

	return out.String()
}

// checkQuoteName holds for any name: one JSON string, on one line, that
// reads back as the name cut to 64 characters (an invalid byte is read as
// U+FFFD), with none of the characters of the set left raw.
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
	if i := strings.IndexFunc(quoted, banktext.IsHidden); i >= 0 {
		t.Fatalf("%q: %q has a character of the set raw at byte %d", name, quoted, i)
	}
	if want := referenceQuote(name); quoted != want {
		t.Fatalf("%q: %q, the reference gives %q", name, quoted, want)
	}
}

// A fixed list that covers each kind of character, joined in many ways, so
// that "go test" checks the property without the fuzzer.
func TestQuoteNameReadsBackAsTheCutName(t *testing.T) {
	if testing.Short() {
		t.Skip("a pure function; the goroutines only split the work")
	}
	pieces := []string{
		"", "a", "Ж", "🐞", "\ufffd", "\xff", "\xc2", "\x85", `"`, `\`, "<", "&", "\u0000", "\u0001", "\u001f", "\u007f", "\u0080",
		"\u0085", "\u009f", "\u00a0", "\u00ad", "\u2028", "\u2029", "\u200b", "\u202e", "\u2066", "\ufeff", "\ufe0f",
		"\ufffc", "\U0001d173", "\U000e0001", "\U000e0fff", "\U000e1000",
	}
	for _, a := range pieces {
		t.Run(fmt.Sprintf("first %+q", a), func(t *testing.T) {
			t.Parallel()
			for _, b := range pieces {
				for _, c := range pieces {
					checkQuoteName(t, a+b+c)
					checkQuoteName(t, strings.Repeat(a, 30)+b+strings.Repeat(c, 40))
				}
			}
		})
	}
}

func FuzzQuoteName(f *testing.F) {
	for _, s := range []string{
		"", "admin", "a\"b\x01", "\\", "\u2028<\u007f", strings.Repeat("ж", 65),
		"\u007f", "\u0080\u0085\u009f", strings.Repeat("a", 63) + "\u0085b", "\xff\xc2\x85", "\x85", "жук 🐞",
		"\u200b", "a\u202eb", "\ufeff", strings.Repeat("a", 63) + "\U000e0001b", strings.Repeat("\U000e0001", 65),
		"\u2066x\u2069", "👩\u200d💻", "\U0001d173\U0001bca0", strings.Repeat("a", 63) + "\u200b" + "\u200b",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		checkQuoteName(t, name)
	})
}
