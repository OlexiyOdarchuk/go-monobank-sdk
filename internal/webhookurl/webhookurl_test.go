package webhookurl

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurltest"
)

// The full table of addresses runs through SetWebHook in personal and
// corporate; this one reaches every branch of Check.
func TestCheck(t *testing.T) {
	invalid, insecure := errors.New("invalid"), errors.New("insecure")
	tests := []struct {
		name, raw string
		want      error
	}{
		{"empty", "", nil},
		{"https with a path", "https://example.com/s3cret", nil},
		{"http on localhost", "http://localhost/s3cret", nil},
		{"http on localhost in capitals", "http://LOCALHOST/s3cret", nil},
		{"http on a loopback IP", "http://[::1]/s3cret", nil},
		{"http on another host", "http://example.com/s3cret", insecure},
		{"unparsable", "https://example.com/s3cret%zz", invalid},
		{"other scheme", "ftp://example.com/s3cret", invalid},
		{"no host", "https:///s3cret", invalid},
		{"userinfo", "https://s3cret@example.com/", invalid},
		{"fragment", "https://example.com/s3cret#", invalid},

		// Whitespace has no place in a URL (RFC 3986, section 2).
		{"trailing space", "https://example.com/s3cret ", invalid},
		{"space in the path", "https://example.com/s3 cret/s3cret", invalid},
		{"space in the query", "https://example.com/?a=s3cret b", invalid},
		{"no-break space", "https://example.com/s3cret\u00a0", invalid},
		{"escaped space", "https://example.com/s3%20cret", nil},

		// A port is 16 bits, and 0 cannot be connected to.
		{"port 1", "https://example.com:1/s3cret", nil},
		{"port 65535", "https://example.com:65535/s3cret", nil},
		{"port 65536", "https://example.com:65536/s3cret", invalid},
		{"port 99999", "https://example.com:99999/s3cret", invalid},
		{"port 0", "https://example.com:0/s3cret", invalid},
		{"empty port", "https://example.com:/s3cret", nil},

		// A name that ends in a number is read as an IPv4 address (WHATWG
		// URL, "ends in a number checker").
		{"IPv4", "https://1.2.3.4/s3cret", nil},
		{"five numbers", "https://1.2.3.4.5/s3cret", invalid},
		{"octet over 255", "https://1.2.3.256/s3cret", invalid},
		{"three numbers", "https://1.2.3/s3cret", invalid},
		{"a number at the end", "https://example.1/s3cret", invalid},
		{"a number at the end, root dot", "https://example.1./s3cret", invalid},
		{"a number at the start", "https://1.example.com/s3cret", nil},
		{"IPv6", "https://[2001:db8::1]:8443/s3cret", nil},
		{"broken IPv6", "https://[2001:db8:::1]/s3cret", invalid},

		// Labels of 1 to 63 characters, 253 in all (RFC 1035, 2.3.4).
		{"one label", "https://bank:8443/s3cret", nil},
		{"underscore", "https://my_service/s3cret", nil},
		{"root dot", "https://example.com./s3cret", nil},
		{"internationalized", "https://приклад.укр/s3cret", nil},
		{"empty label", "https://example..com/s3cret", invalid},
		{"leading dot", "https://.example.com/s3cret", invalid},
		{"only a dot", "https://./s3cret", invalid},
		{"label of 63", "https://" + strings.Repeat("a", 63) + ".com/s3cret", nil},
		{"label of 64", "https://" + strings.Repeat("a", 64) + ".com/s3cret", invalid},
		{"name of 253", "https://" + strings.Repeat("a.", 125) + "com/s3cret", nil},
		{"name of 254", "https://" + strings.Repeat("a.", 125) + "coma/s3cret", invalid},
		{"punctuation in the host", "https://exam!ple.com/s3cret", invalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Check(tc.raw, invalid, insecure)
			if tc.want == nil {
				assert.NoError(t, err)

				return
			}
			assert.ErrorIs(t, err, tc.want)
			assert.NotContains(t, err.Error(), "s3cret")
		})
	}
}

// An address that may be read as another address is refused, and the error
// says by which rule. http on another host does not come first: a caller may
// let that through.
func TestCheck_mayBeReadAsAnother(t *testing.T) {
	invalid, insecure := errors.New("invalid"), errors.New("insecure")
	for _, tc := range webhookurltest.Refused {
		t.Run(tc.Name, func(t *testing.T) {
			for _, raw := range []string{tc.URL, strings.Replace(tc.URL, "https:", "http:", 1)} {
				err := Check(raw, invalid, insecure)
				require.ErrorIs(t, err, invalid)
				assert.NotErrorIs(t, err, insecure)
				assert.ErrorContains(t, err, tc.Rule)
				assert.NotContains(t, err.Error(), webhookurltest.Secret)
				assert.NotContains(t, err.Error(), "ample")
			}
		})
	}
	for _, tc := range slices.Concat(webhookurltest.Allowed, webhookurltest.AllowedNonASCII) {
		t.Run(tc.Name, func(t *testing.T) {
			assert.NoError(t, Check(tc.URL, invalid, insecure))
		})
	}
}

// The rules of the host are not applied to userinfo, which has its own.
func TestCheck_userinfoKeepsItsRule(t *testing.T) {
	invalid := errors.New("invalid")
	for _, raw := range []string{"https://a%20b@example.com/s3cret", "https://a:%40@example.com/s3cret"} {
		assert.ErrorContains(t, Check(raw, invalid, invalid), "userinfo")
	}
}
