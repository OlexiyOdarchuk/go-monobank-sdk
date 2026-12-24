package banktext_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
)

func TestEscape(t *testing.T) {
	for _, tc := range []struct{ name, s, want string }{
		{"empty", "", ""},
		{"Ukrainian", "Невірний рахунок: п’ять об'єктів, ґанок, Їжак", "Невірний рахунок: п’ять об'єктів, ґанок, Їжак"},
		{"punctuation and symbols", `Ліміт — 5 € «так» "x" 🐈…`, `Ліміт — 5 € «так» "x" 🐈…`},
		{"no-break space", "5\u00a0000", "5\u00a0000"},
		{"combining mark", "и\u0306", "и\u0306"},
		{"line break", "a\nb", `a\nb`},
		{"carriage return", "a\rb", `a\rb`},
		{"tab", "a\tb", `a\tb`},
		{"NUL", "a\x00b", `a\u{0}b`},
		{"escape", "a\x1b[2J", `a\u{1b}[2J`},
		{"last C0", "a\x1fb", `a\u{1f}b`},
		{"DEL", "a\x7fb", `a\u{7f}b`},
		{"first C1", "a\u0080b", `a\u{80}b`},
		{"next line", "a\u0085b", `a\u{85}b`},
		{"last C1", "a\u009fb", `a\u{9f}b`},
		{"line separator", "a\u2028b", `a\u{2028}b`},
		{"paragraph separator", "a\u2029b", `a\u{2029}b`},
		{"zero-width space", "a\u200bb", `a\u{200b}b`},
		{"byte order mark", "\ufeffa", `\u{feff}a`},
		{"soft hyphen", "a\u00adb", `a\u{ad}b`},
		{"bidirectional override", "a\u202eb", `a\u{202e}b`},
		{"bidirectional isolate", "a\u2066b\u2069", `a\u{2066}b\u{2069}`},
		{"tag character", "a\U000e0041b", `a\u{e0041}b`},
		{"last before the interlinear annotation", "a\ufff8b", `a\u{fff8}b`},
		{"interlinear annotation", "a\ufff9b\ufffac\ufffb", `a\u{fff9}b\u{fffa}c\u{fffb}`},
		{"first after the interlinear annotation", "a\ufffcb", "a\ufffcb"},
		{"variation selector", "❤\ufe0f", `❤\u{fe0f}`},
		{"backslash", `a\b`, `a\\b`},
		{"backslash and n next to a line break", "x\\ny\nz", `x\\ny\nz`},
		{"text that looks like an escape", `\u{202e}`, `\\u{202e}`},
		{"invalid UTF-8", "a\xff\xc3b", "a\ufffd\ufffdb"},
		{"invalid UTF-8 beside an escape", "\xd0\n", "\ufffd" + `\n`},
		{"replacement character", "a\ufffdb", "a\ufffdb"},
		{"at both ends", "\n\u0456\n", `\n` + "\u0456" + `\n`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, banktext.Escape(tc.s))
		})
	}
}

// hidden tells from the tables of the unicode package, not from those of
// the code under test, whether r has to be escaped. The last case derives
// Default_Ignorable_Code_Point as DerivedCoreProperties.txt states it.
func hidden(r rune) bool {
	switch {
	case r == '\\', unicode.Is(unicode.Cc, r), r == 0x2028, r == 0x2029,
		0xfff9 <= r && r <= 0xfffb: // interlinear annotation: not of the property, added to it
		return true
	case unicode.Is(unicode.White_Space, r),
		0x13430 <= r && r <= 0x1345f, // Egyptian hieroglyph format controls
		unicode.Is(unicode.Prepended_Concatenation_Mark, r):
		return false
	}

	return unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Cf, unicode.Variation_Selector)
}

func TestEscape_everyCharacter(t *testing.T) {
	short := map[rune]string{'\n': `\n`, '\r': `\r`, '\t': `\t`, '\\': `\\`}
	n := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		want := string(r)
		if hidden(r) {
			n++
			want = short[r]
			if want == "" {
				want = fmt.Sprintf(`\u{%x}`, r)
			}
		}
		if got := banktext.Escape(string(r)); got != want {
			t.Fatalf("%U: got %q, want %q", r, got, want)
		}
	}
	// 65 control characters, 2 separators, the backslash, the 4174 code
	// points of Default_Ignorable_Code_Point and 3 interlinear annotation
	// characters.
	assert.Equal(t, 65+2+1+4174+3, n)
}

// IsHidden is the set that Escape writes out, without the backslash: that one
// Escape doubles for another reason, and monobank-rs keeps it out of its
// is_hidden too. The relay quotes a field name with the same set, so this is
// where the two are tied: IsHidden against the set stated through the unicode
// package (hidden), and against what Escape does to the character.
func TestIsHidden_everyCharacter(t *testing.T) {
	n := 0
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		want := hidden(r) && r != '\\'
		if got := banktext.IsHidden(r); got != want {
			t.Fatalf("%U: IsHidden is %v, want %v", r, got, want)
		}
		if escaped := banktext.Escape(string(r)) != string(r); escaped != (want || r == '\\') {
			t.Fatalf("%U: Escape changes it: %v, but IsHidden is %v", r, escaped, want)
		}
		if want {
			n++
		}
	}
	// The count of TestEscape_everyCharacter without the backslash.
	assert.Equal(t, 65+2+4174+3, n)
}

func TestIsHidden_edges(t *testing.T) {
	for _, tc := range []struct {
		name   string
		r      rune
		hidden bool
	}{
		{"NUL", 0x00, true},
		{"last C0", 0x1f, true},
		{"space", 0x20, false},
		{"tilde", 0x7e, false},
		{"DEL", 0x7f, true},
		{"first C1", 0x80, true},
		{"last C1", 0x9f, true},
		{"no-break space", 0xa0, false},
		{"soft hyphen", 0xad, true},
		{"last of the specials run before the annotation", 0xfff8, true},
		{"the first interlinear annotation character", 0xfff9, true},
		{"the last interlinear annotation character", 0xfffb, true},
		{"the object replacement character", 0xfffc, false},
		{"the line separator", 0x2028, true},
		{"the paragraph separator", 0x2029, true},
		{"before the bidirectional embeddings", 0x2027, false},
		{"the first bidirectional embedding", 0x202a, true},
		{"after the bidirectional controls", 0x202f, false},
		{"a backslash is not hidden, it is doubled", '\\', false},
		{"letter", 'ї', false},
		{"emoji", 0x1f41e, false},
		{"the first tag character", 0xe0000, true},
		{"the last of the plane 14 block", 0xe0fff, true},
		{"after the plane 14 block", 0xe1000, false},
		{"the largest rune", unicode.MaxRune, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.hidden, banktext.IsHidden(tc.r))
		})
	}
}

func TestLine(t *testing.T) {
	for _, tc := range []struct{ name, s, want string }{
		{"empty", "", ""},
		{"511", strings.Repeat("a", 511), strings.Repeat("a", 511)},
		{"512", strings.Repeat("a", 512), strings.Repeat("a", 512)},
		{"513", strings.Repeat("a", 512) + "b", strings.Repeat("a", 512) + "…"},
		{"512 of two bytes", strings.Repeat("ї", 512), strings.Repeat("ї", 512)},
		{"513 of two bytes", strings.Repeat("ї", 513), strings.Repeat("ї", 512) + "…"},
		{"last one of four bytes", strings.Repeat("a", 511) + "🐈b", strings.Repeat("a", 511) + "🐈…"},
		{"an escape counts as one character", strings.Repeat("\n", 513), strings.Repeat(`\n`, 512) + "…"},
		{"the last one is an escape", strings.Repeat("a", 511) + "\u202eb", strings.Repeat("a", 511) + `\u{202e}…`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, banktext.Line(tc.s))
		})
	}
}

// unescape reads the text back. ok is false if a backslash begins
// anything that Escape does not write.
func unescape(s string) (out string, ok bool) {
	var b strings.Builder
	for s != "" {
		if s[0] != '\\' {
			r, size := utf8.DecodeRuneInString(s)
			b.WriteRune(r)
			s = s[size:]

			continue
		}
		if len(s) < 2 {
			return "", false
		}
		kind := s[1]
		s = s[2:]
		switch kind {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case '\\':
			b.WriteByte('\\')
		case 'u':
			digits, rest, found := strings.Cut(strings.TrimPrefix(s, "{"), "}")
			n, err := strconv.ParseUint(digits, 16, 32)
			if !found || err != nil || s[0] != '{' {
				return "", false
			}
			b.WriteRune(rune(n))
			s = rest
		default:
			return "", false
		}
	}

	return b.String(), true
}

func FuzzEscape(f *testing.F) {
	for _, s := range []string{
		"", "Невірний рахунок", "a\nb\r\tc\x00\x7f", `x\ny` + "\n", "\u2028\u2029\u200b\u202e\ufff9\ufffb\U000e0041",
		"\xff\xd0", `\u{202e}`, `\`, strings.Repeat("\n", 600), strings.Repeat("🐈", 513),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := banktext.Escape(s)
		require.True(t, utf8.ValidString(got))
		back, ok := unescape(got)
		require.True(t, ok, "%q", got)
		require.Equal(t, string([]rune(s)), back, "reads back, with U+FFFD for bytes that are not UTF-8")
		for _, r := range got {
			require.False(t, r != '\\' && hidden(r), "%U in %q", r, got)
		}

		line := banktext.Line(s)
		if r := []rune(s); len(r) > 512 {
			require.Equal(t, banktext.Escape(string(r[:512]))+"…", line)
		} else {
			require.Equal(t, got, line)
		}
	})
}
