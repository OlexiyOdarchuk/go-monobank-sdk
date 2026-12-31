package redact_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// The expected values below follow each helper's documented rule, not its
// output: IBAN keeps the country code and the last four characters, but a
// value of 8 bytes or fewer, or with a non-ASCII character, is hidden
// entirely; Phone and Email are always hidden entirely (an empty value stays
// empty). The length limits count bytes, as the helpers do.

func TestIBANBoundaries(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"one character", "U", "***"},
		{"six bytes", "UA1234", "***"},
		{"seven bytes", "UA12345", "***"},
		{"eight bytes, the longest hidden value", "UA123456", "***"},
		{"nine bytes, the shortest kept form", "UA1234567", "UA***4567"},
		{"six bytes of two-byte runes", "ÄÄÄ", "***"},
		{"a non-ASCII character hides a long value", "UAÄÄÄ1234", "***"},
		{"invalid UTF-8 within six bytes", "\xff\xfe\xfd", "***"},
	}
	for _, c := range cases {
		if got := redact.IBAN(c.in); got != c.want {
			t.Errorf("%s: IBAN(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestPhoneBoundaries(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"one character", "1", "***"},
		{"four bytes", "1234", "***"},
		{"five bytes", "12345", "***"},
		{"a full number", "+380671234567", "***"},
		{"four bytes of two-byte runes", "ЖЖ", "***"},
		{"multi-byte runes around a number", "тел.+380671234567", "***"},
		{"invalid UTF-8 within four bytes", "\xff\xfe", "***"},
	}
	for _, c := range cases {
		if got := redact.Phone(c.in); got != c.want {
			t.Errorf("%s: Phone(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestEmailBoundaries(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"one character", "o", "***"},
		{"only an at sign", "@", "***"},
		{"at sign first, no local part", "@example.com", "***"},
		{"one-letter local part", "o@example.com", "***"},
		{"two-letter local part", "ol@example.com", "***"},
		{"two at signs", "o@x@example.com", "***"},
		{"multi-byte first letter", "ölena@example.com", "***"},
		{"Cyrillic address", "олена@приклад.укр", "***"},
		{"invalid UTF-8 first byte", "\xffolena@example.com", "***"},
	}
	for _, c := range cases {
		if got := redact.Email(c.in); got != c.want {
			t.Errorf("%s: Email(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestPANHidesAnyNonASCIIByte(t *testing.T) {
	// 0x80 is the lowest non-ASCII byte. On its own it is not valid UTF-8,
	// but it is still not a digit, so the value is no card number.
	if got := redact.PAN("41111111111\x801111"); got != redact.Mask {
		t.Errorf("PAN with a 0x80 byte = %q, want %q", got, redact.Mask)
	}
}

func TestPANLengthBoundary(t *testing.T) {
	// A card number has 13 to 19 digits: a value under 13 bytes is hidden,
	// one of 13 keeps only the last four digits.
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"twelve digits", "411111111111", "***"},
		{"thirteen digits, the shortest kept form", "4111111111111", "***1111"},
		{"sixteen digits", "4111111111111234", "***1234"},
	}
	for _, c := range cases {
		if got := redact.PAN(c.in); got != c.want {
			t.Errorf("%s: PAN(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestSnippetCutBoundary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"one byte under the limit", "ab", 3, "ab"},
		{"exactly at the limit is not cut", "abc", 3, "abc"},
		{"one byte over the limit is cut", "abcd", 3, "abc…"},
	}
	for _, c := range cases {
		if got := redact.Snippet([]byte(c.in), c.n); got != c.want {
			t.Errorf("%s: Snippet(%q, %d) = %q, want %q", c.name, c.in, c.n, got, c.want)
		}
	}
}

func TestSnippetControlCharacters(t *testing.T) {
	// A control character of ASCII (up to 0x1f, and 0x7f) becomes a space, so
	// the text stays on one line; its printable neighbours are kept.
	if got, want := redact.Snippet([]byte("a\x00b\x1fc d!e~f\x7fg"), 100), "a b c d!e~f g"; got != want {
		t.Errorf("Snippet = %q, want %q", got, want)
	}
}
