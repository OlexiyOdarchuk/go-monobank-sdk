// Package webhookurltest has the addresses for the tests of the methods that
// check a webhook address with package webhookurl.
package webhookurltest

// Secret is in every address, so a test can check that an error does not
// quote it.
const Secret = "s3cret"

// Case is an address and the rule that refuses it.
type Case struct {
	Name, URL string
	// Rule is a part of the error's text.
	Rule string
	// Path reports whether the rule is about the path; the others are about
	// the host.
	Path bool
}

const (
	invisible = "invisible"
	lookalike = "full-width"
	escaped   = "%"
	number    = "host is not valid"
	dots      = `segment "." or ".."`
	backslash = "backslash"
	notUTF8   = "UTF-8"
	other     = "not a letter, a digit or a mark"
	direction = "writing directions"
)

// Refused are the addresses that may be read as another address. The
// invisible characters are of the Unicode category Cf; U+3002, U+FF0E and
// U+FF61 are read as a dot of the host (UTS #46).
var Refused = []Case{
	{"U+200B in the host", "https://exam\u200bple.com/s3cret", invisible, false},
	{"U+00AD in the host", "https://exam\u00adple.com/s3cret", invisible, false},
	{"U+2060 in the host", "https://exam\u2060ple.com/s3cret", invisible, false},
	{"U+FEFF before the host", "https://\ufeffexample.com/s3cret", invisible, false},
	{"U+FEFF after the host", "https://example.com\ufeff/s3cret", invisible, false},
	{"U+200E after the host, with a port", "https://example.com\u200e:8443/s3cret", invisible, false},
	{"U+200D in an internationalized name", "https://при\u200dклад.укр/s3cret", invisible, false},
	{"U+E0061 in the host", "https://exam\U000e0061ple.com/s3cret", invisible, false},

	{"U+FE0F in the host", "https://exam\ufe0fple.com/s3cret", invisible, false},
	{"U+180B in the host", "https://exam\u180bple.com/s3cret", invisible, false},
	{"U+E0100 in the host", "https://exam\U000e0100ple.com/s3cret", invisible, false},
	{"U+034F in the host", "https://exam\u034fple.com/s3cret", invisible, false},
	{"U+3164, a letter that is not drawn", "https://exam\u3164ple.com/s3cret", invisible, false},

	{"circled letter", "https://\u24d4xample.com/s3cret", other, false},
	{"circled digit", "https://\u2460.example.com/s3cret", other, false},
	{"superscript digit", "https://example\u00b2.com/s3cret", other, false},
	{"Roman numeral", "https://example\u2163.com/s3cret", other, false},
	{"one dot leader", "https://example\u2024com/s3cret", other, false},
	{"fraction slash", "https://example.com\u2044a.example/s3cret", other, false},
	{"U+FF65, half-width middle dot", "https://a\uff65b.example/s3cret", other, false},
	{"U+2160, a letter number like U+3007", "https://a\u2160.example/s3cret", other, false},
	{"emoji", "https://\U0001f4b3.example.com/s3cret", other, false},
	{"replacement character", "https://exam\ufffdple.com/s3cret", other, false},

	{"U+3002 as a dot", "https://example\u3002com/s3cret", lookalike, false},
	{"U+FF0E as a dot", "https://example\uff0ecom/s3cret", lookalike, false},
	{"U+FF61 as a dot", "https://example\uff61com/s3cret", lookalike, false},
	{"U+3002 as the root dot", "https://example.com\u3002/s3cret", lookalike, false},
	{"full-width letter", "https://\uff45xample.com/s3cret", lookalike, false},
	{"full-width digits", "https://\uff11.2.3.4/s3cret", lookalike, false},
	{"full-width, the first", "https://a\uff01.com/s3cret", lookalike, false},
	{"full-width, the last", "https://a\uff5e.com/s3cret", lookalike, false},

	{"U+1D7CF as the last digit of an IPv4", "https://127.0.0.\U0001d7cf/s3cret", lookalike, false},
	{"styled digits, the first", "https://a\U0001d7ce.com/s3cret", lookalike, false},
	{"styled digits, the last", "https://a\U0001d7ff.com/s3cret", lookalike, false},
	{"segmented digits, the first", "https://127.0.0.\U0001fbf0/s3cret", lookalike, false},
	{"segmented digits, the last", "https://127.0.0.\U0001fbf9/s3cret", lookalike, false},

	{"escaped letter in the host", "https://%65xample.com/s3cret", escaped, false},
	{"escaped U+200B in the host", "https://exam%E2%80%8Bple.com/s3cret", escaped, false},
	{"escaped letters outside ASCII", "https://%D0%B0.com/s3cret", escaped, false},
	{"IPv6 zone", "https://[fe80::1%25eth0]/s3cret", escaped, false},

	{"two numbers", "https://127.1/s3cret", number, false},
	{"one number", "https://2130706433/s3cret", number, false},
	{"one hexadecimal number", "https://0x7f000001/s3cret", number, false},
	{"hexadecimal at the end", "https://127.0.0.0X1/s3cret", number, false},
	{"hexadecimal without digits", "https://127.0x/s3cret", number, false},

	{"..", "https://example.com/a/../s3cret", dots, true},
	{".. at the start", "https://example.com/../s3cret", dots, true},
	{".. at the end", "https://example.com/s3cret/..", dots, true},
	{".. before a query", "https://example.com/s3cret/..?a=b", dots, true},
	{".", "https://example.com/./s3cret", dots, true},
	{". at the end", "https://example.com/s3cret/.", dots, true},
	{"%2e", "https://example.com/%2e/s3cret", dots, true},
	{"%2E%2E", "https://example.com/a/%2E%2E/s3cret", dots, true},
	{"%2e%2E", "https://example.com/a/%2e%2E/s3cret", dots, true},
	{".%2e", "https://example.com/a/.%2e/s3cret", dots, true},
	{"%2E. at the end", "https://example.com/s3cret/%2E.", dots, true},
	{"backslash in the host", `https://example.com\a.example/s3cret`, backslash, false},
	{"backslash after the scheme", `https:\\example.com/s3cret`, backslash, false},
	{"backslash in the path", `https://example.com/a\..\s3cret`, backslash, true},
	{"backslash in the query", `https://example.com/s3cret?a=\`, backslash, true},

	{"not UTF-8 in the host", "https://exam\xffple.com/s3cret", notUTF8, false},
	{"not UTF-8 in the path", "https://example.com/\xd0/s3cret", notUTF8, true},
	{"not UTF-8 in the query", "https://example.com/s3cret?a=\xff", notUTF8, true},

	{".. on loopback", "https://localhost/a/../s3cret", dots, true},
	// RFC 5893, section 2, rules 1, 2 and 5.
	{"Latin letter and Arabic-Indic digits", "https://a\u0661\u0662.example/s3cret", direction, false},
	{"U+0660 alone", "https://\u0660.example/s3cret", direction, false},
	{"U+0669 alone", "https://\u0669.example/s3cret", direction, false},
	{"Latin letter and Rohingya digit", "https://a\U00010d30.example/s3cret", direction, false},
	{"Latin letter and N'Ko digit", "https://a\u07c1.example/s3cret", direction, false},
	{"Latin, then Hebrew", "https://ab\u05d3\u05d5.example/s3cret", direction, false},
	{"Hebrew, then Latin", "https://\u05d3\u05d5ab.example/s3cret", direction, false},
	{"Hebrew, then Latin, in the last label", "https://example.\u05d3b:8443/s3cret", direction, false},
	{"Arabic and Cyrillic", "https://\u0628\u0438.example/s3cret", direction, false},
	{"ASCII digit, then Hebrew", "https://1\u05d3.example/s3cret", direction, false},
	{"hyphen, then Arabic", "https://-\u0628.example/s3cret", direction, false},
	{"mark, then Hebrew", "https://\u05bc\u05d3.example/s3cret", direction, false},
}

// Allowed are addresses that look like the refused ones and are sent as they
// were written.
var Allowed = []Case{
	{Name: "letter case", URL: "HTTPS://Example.COM/S3cret"},
	{Name: "port 443", URL: "https://example.com:443/s3cret"},
	{Name: "root dot", URL: "https://example.com./s3cret"},
	{Name: "dots inside a segment", URL: "https://example.com/v1.2/a..b/s3cret"},
	{Name: "segment of three dots", URL: "https://example.com/.../s3cret"},
	{Name: "segments that begin or end with dots", URL: "https://example.com/.well-known/..a/b../s3cret"},
	{Name: "escaped dot inside a segment", URL: "https://example.com/v1%2e2/s3cret"},
	{Name: "escaped escape", URL: "https://example.com/%252e%252e/s3cret"},
	{Name: "dots in the query", URL: "https://example.com/s3cret?a=/../b"},
	{Name: "empty segments", URL: "https://example.com//a//s3cret"},
	{Name: "xn-- form of a name with U+00DF", URL: "https://xn--strae-oqa.example/s3cret"},
	{Name: "xn-- form of a refused name", URL: "https://xn--ls8h.example/s3cret"},
	{Name: "hexadecimal in another label", URL: "https://0x7f.example.com/s3cret"},
	{Name: "a last label that begins as hexadecimal", URL: "https://example.0xyz/s3cret"},
}

// AllowedNonASCII are allowed too, but not where a header carries the
// address.
var AllowedNonASCII = []Case{
	{Name: "internationalized name", URL: "https://приклад.укр/s3cret"},
	{Name: "internationalized name, letter case", URL: "https://Приклад.УКР/s3cret"},
	{Name: "Hindi name, with marks", URL: "https://हिन्दी.भारत/s3cret"},
	{Name: "Thai name, with marks", URL: "https://ที่นี่.ไทย/s3cret"},
	// UTS #46 maps these two vowels to two characters each: a parser that does
	// so must not refuse the name for it.
	{Name: "Thai name with U+0E33", URL: "https://น\u0e49\u0e33.ไทย/s3cret"},
	{Name: "Lao name with U+0EB3", URL: "https://ນ\u0ec9\u0eb3.ລາວ/s3cret"},
	{Name: "decomposed letter, as macOS copies it", URL: "https://и\u0306од.укр/s3cret"},
	{Name: "ASCII letter and a combining mark", URL: "https://cafe\u0301.example/s3cret"},
	{Name: "U+30FB in a Japanese name", URL: "https://ア\u30fbイ.example/s3cret"},
	{Name: "U+3007 in a Chinese name", URL: "https://二\u3007.example/s3cret"},
	{Name: "U+00B7 in a Catalan name", URL: "https://col\u00b7lega.example/s3cret"},
	{Name: "digits of another script", URL: "https://a\u0967\u0968.example/s3cret"},
	// RFC 5893, section 2: a label that begins with a right-to-left letter may
	// have digits, a hyphen and marks, and the other labels may be Latin.
	{Name: "Arabic letter and Arabic-Indic digits", URL: "https://\u0627\u0661\u0662.example/s3cret"},
	{Name: "Hebrew name in a Latin domain", URL: "https://\u05d3\u05d5\u05d2\u05de\u05d4.example:8443/s3cret"},
	{Name: "Latin name in a Hebrew domain", URL: "https://example.\u05d3\u05d5\u05d2\u05de\u05d4/s3cret"},
	{Name: "Hebrew name with ASCII digits", URL: "https://\u05d3\u05d512\u05d2.example/s3cret"},
	{Name: "Arabic name with ASCII digits", URL: "https://\u0628\u064612.example/s3cret"},
	{Name: "Hebrew name with a hyphen", URL: "https://\u05d3\u05d5-\u05d2.example/s3cret"},
	{Name: "Hebrew name with a mark", URL: "https://\u05d3\u05bc\u05d5.example/s3cret"},
	{Name: "Arabic name with a mark at the end", URL: "https://\u0628\u064e.example/s3cret"},
	{Name: "Arabic name with U+0640", URL: "https://\u0628\u0640\u0646.example/s3cret"},
	{Name: "N'Ko digits, which are right-to-left", URL: "https://\u07c1\u07ca.example/s3cret"},
	// U+06F0 to U+06F9 have the class of the ASCII digits.
	{Name: "Latin letter and Persian digits", URL: "https://a\u06f1\u06f2.example/s3cret"},
	{Name: "Persian digits alone", URL: "https://\u06f1\u06f2.example/s3cret"},
	{Name: "Japanese and Chinese names", URL: "https://例え.中国/s3cret"},
	{Name: "invisible, full-width and other characters in the path", URL: "https://example.com/a\u200b\uff0e\ufe0f\u24d4/s3cret"},
}
