package redact_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// The expected values below follow each helper's documented rule, not its
// output: IBAN keeps the country code and the last four characters, Phone
// the last two digits, Email the first letter of the local part and the
// domain. The length limits count bytes, as the helpers do.

func TestIBANBoundaries(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"one character", "U", "***"},
		{"six bytes, one under the shortest kept form", "UA1234", "***"},
		{"seven bytes, the shortest kept form", "UA12345", "UA***2345"},
		{"eight bytes", "UA123456", "UA***3456"},
		{"six bytes of two-byte runes", "ÄÄÄ", "***"},
		{"multi-byte runes in the hidden middle", "UAÄÄÄ1234", "UA***1234"},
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
		{"four bytes, one under the shortest kept form", "1234", "***"},
		{"five bytes, the shortest kept form", "12345", "***45"},
		{"six bytes", "123456", "***56"},
		{"four bytes of two-byte runes", "ЖЖ", "***"},
		{"multi-byte runes in the hidden part", "тел.+380671234567", "***67"},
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
		{"one-letter local part", "o@example.com", "o***@example.com"},
		{"two-letter local part", "ol@example.com", "o***@example.com"},
		{"the last at sign splits off the domain", "o@x@example.com", "o***@example.com"},
		{"multi-byte first letter", "ölena@example.com", "ö***@example.com"},
		{"Cyrillic local part", "олена@приклад.укр", "о***@приклад.укр"},
		{"invalid UTF-8 first byte", "\xffolena@example.com", "\uFFFD***@example.com"},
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
