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

	{"U+3002 as a dot", "https://example\u3002com/s3cret", lookalike, false},
	{"U+FF0E as a dot", "https://example\uff0ecom/s3cret", lookalike, false},
	{"U+FF61 as a dot", "https://example\uff61com/s3cret", lookalike, false},
	{"U+3002 as the root dot", "https://example.com\u3002/s3cret", lookalike, false},
	{"full-width letter", "https://\uff45xample.com/s3cret", lookalike, false},
	{"full-width digits", "https://\uff11.2.3.4/s3cret", lookalike, false},
	{"full-width, the first", "https://a\uff01.com/s3cret", lookalike, false},
	{"full-width, the last", "https://a\uff5e.com/s3cret", lookalike, false},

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
	{".. on loopback", "https://localhost/a/../s3cret", dots, true},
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
	{Name: "hexadecimal in another label", URL: "https://0x7f.example.com/s3cret"},
	{Name: "a last label that begins as hexadecimal", URL: "https://example.0xyz/s3cret"},
}

// AllowedNonASCII are allowed too, but not where a header carries the
// address.
var AllowedNonASCII = []Case{
	{Name: "internationalized name", URL: "https://приклад.укр/s3cret"},
	{Name: "internationalized name, letter case", URL: "https://Приклад.УКР/s3cret"},
	{Name: "invisible and full-width characters in the path", URL: "https://example.com/a\u200b\uff0e/s3cret"},
}
