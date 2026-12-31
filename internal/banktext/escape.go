package banktext

import (
	"strconv"
	"strings"
	"unicode"
)

// maxLineCharacters bounds [Line]. It is the limit of monobank-rs.
const maxLineCharacters = 512

// Line returns the first 512 characters of s, escaped by [Escape], with
// an ellipsis if there were more. The characters are counted before the
// escaping, so the cut never falls inside an escape.
func Line(s string) string { return Escape(Short(s)) }

// Short is [Line] without the escaping, for JSON, which has its own.
func Short(s string) string {
	if cut := First(s, maxLineCharacters); len(cut) < len(s) {
		return cut + "…"
	}

	return s
}

// Escape returns s as valid UTF-8 on one line, with every character that
// is not drawn as itself written out: control characters, the line and
// paragraph separators, the characters Unicode lists as
// Default_Ignorable_Code_Point (zero-width characters, bidirectional
// controls, variation selectors and others), and the interlinear
// annotation characters U+FFF9 to U+FFFB, which that property leaves out
// although they are not drawn either. They become \n, \r, \t or
// the code point in hexadecimal, as in \u{202e}. A backslash becomes \\,
// so that an escape differs from the same characters in s. A byte that is
// not UTF-8 becomes U+FFFD. Everything else, letters of any alphabet
// included, stays as it is.
//
// The set and the form are agreed with monobank-rs, so that both SDKs print
// the same text (the Rust SDK adds U+FFF9 to U+FFFB and the ellipsis of
// [Line] in monobank-rs#362).
func Escape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s { // an invalid byte is read as U+FFFD
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case IsHidden(r):
			b.WriteString(`\u{` + strconv.FormatInt(int64(r), 16) + `}`)
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

// IsHidden reports whether r is one of the characters that [Escape] writes
// out instead of drawing: control characters, the line and paragraph
// separators, the Default_Ignorable_Code_Point characters and the
// interlinear annotation characters U+FFF9 to U+FFFB. The backslash is not
// one of them: Escape doubles it so that an escape differs from the same
// characters in the text, which is not a matter of the character being
// invisible.
//
// Other text of the SDK that must stay on one line and unambiguous (the name
// of a field a relay quotes) escapes by this function, so that there is one
// list of the characters.
func IsHidden(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || isDefaultIgnorable(r) ||
		'\ufff9' <= r && r <= '\ufffb' // not of the property, which leaves them out
}

// isDefaultIgnorable reports whether r is a Default_Ignorable_Code_Point
// of Unicode's DerivedCoreProperties.txt. The unicode package has no table
// of this property, only of some it is derived from.
func isDefaultIgnorable(r rune) bool {
	switch {
	case r == 0x00ad,
		r == 0x034f,
		r == 0x061c,
		0x115f <= r && r <= 0x1160,
		0x17b4 <= r && r <= 0x17b5,
		0x180b <= r && r <= 0x180f,
		0x200b <= r && r <= 0x200f,
		0x202a <= r && r <= 0x202e,
		0x2060 <= r && r <= 0x206f,
		r == 0x3164,
		0xfe00 <= r && r <= 0xfe0f,
		r == 0xfeff,
		r == 0xffa0,
		0xfff0 <= r && r <= 0xfff8,
		0x1bca0 <= r && r <= 0x1bca3,
		0x1d173 <= r && r <= 0x1d17a,
		0xe0000 <= r && r <= 0xe0fff:
		return true
	}

	return false
}
