package relay

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurltest"
)

// relay/1 has two answers for a refused target: a host against the address
// rules is TARGET_ADDRESS_FORBIDDEN, text that is not a URL the relay reads
// is BAD_REQUEST.
func TestCheckTargetURL_mayBeReadAsAnother(t *testing.T) {
	for _, tc := range webhookurltest.Refused {
		t.Run(tc.Name, func(t *testing.T) {
			err := checkTargetURL(tc.URL, "https://relay.example/hook", true)
			if tc.Path {
				require.ErrorIs(t, err, errBadURL)
				assert.ErrorContains(t, err, tc.Rule)
			} else if !strings.ContainsAny(tc.URL, `%\`) {
				require.ErrorIs(t, err, errAddressForbidden)
			}
			require.Error(t, err)
			assert.NotContains(t, err.Error(), webhookurltest.Secret)
		})
	}
	for _, tc := range webhookurltest.Allowed {
		// The target rules allow letters, digits and hyphens in the host.
		assert.NoError(t, checkTargetURL(tc.URL, "https://relay.example/hook", true), tc.Name)
	}
}

// The addresses in code: a target's, plain http too, and the relay's own.
func TestNew_addressMayBeReadAsAnother(t *testing.T) {
	for _, tc := range webhookurltest.Refused {
		t.Run(tc.Name, func(t *testing.T) {
			for _, raw := range []string{tc.URL, strings.Replace(tc.URL, "https:", "http:", 1)} {
				_, err := New(Options{AnyAccount: true, Targets: []Target{{URL: raw, AllowInsecure: true}}})
				require.ErrorContains(t, err, tc.Rule)
				assert.NotContains(t, err.Error(), webhookurltest.Secret)

				_, err = New(Options{AnyAccount: true, API: &APIOptions{IngressURL: raw}})
				require.ErrorIs(t, err, ErrInvalidAPIOptions)
				assert.ErrorContains(t, err, tc.Rule)
				assert.NotContains(t, err.Error(), webhookurltest.Secret)
			}
		})
	}
	for _, tc := range slices.Concat(webhookurltest.Allowed, webhookurltest.AllowedNonASCII) {
		_, err := New(Options{AnyAccount: true, Targets: []Target{{URL: tc.URL}}})
		assert.NoError(t, err, tc.Name)
	}
	for _, tc := range webhookurltest.Allowed {
		_, err := New(Options{AnyAccount: true, API: &APIOptions{IngressURL: tc.URL}})
		assert.NoError(t, err, tc.Name)
	}
}

// The host and port of the relay's own address are written as for a target
// registered over HTTP. Which address or port it is does not matter.
func TestNew_ingressHostAndPortAsWritten(t *testing.T) {
	const (
		ascii  = "the host must be ASCII, a name in its xn-- form"
		ipv6   = "the host must be an IPv6 address in canonical form"
		name   = "the host must be a DNS name or an IP address in canonical form"
		port   = "the port must be from 1 to 65535, without a leading zero"
		noPort = "the port is empty"
	)
	for raw, rule := range map[string]string{
		"https://приклад.укр/s3cret":               ascii,
		"http://приклад.укр/s3cret":                ascii,
		"https://relay.bücher.example:8443/s3cret": ascii,
		"https://e\u212aample.com/s3cret":          ascii, // k in lower case
		"https://\u0130ngress.example/s3cret":      ascii, // i in lower case
		"https://[2606:4700:0:0::1111]/s3cret":     ipv6,
		"https://[2606:4700::0:1111]/s3cret":       ipv6,
		"http://[0:0:0:0:0:0:0:1]:8080/s3cret":     ipv6,
		"https://relay_1.example/s3cret":           name,
		"https://-relay.example/s3cret":            name,
		"https://relay.example:0443/s3cret":        port,
		"https://relay.example:08443/s3cret":       port,
		"http://10.0.0.1:080/s3cret":               port,
		"https://relay.example:/s3cret":            noPort,
		"https://[2606:4700::1111]:/s3cret":        noPort,

		"https://xn--80aikifvh.xn--j1amh/s3cret":     "",
		"https://relay.example/приклад/s3cret?a=укр": "",
		"https://[2606:4700::1111]/s3cret":           "",
		"https://[2606:4700::ABCD]:8443/s3cret":      "",
		"https://relay.example./s3cret":              "",
		"HTTPS://Relay.EXAMPLE/s3cret":               "",
		"http://relay.example:80/s3cret":             "",
		"https://relay.example:1/s3cret":             "",
		"https://relay.example:1024/s3cret":          "",
		"https://relay.example:65535/s3cret":         "",
		"http://localhost:8080/s3cret":               "",
		"http://127.0.0.1:8080/s3cret":               "",
		"http://[::1]:8080/s3cret":                   "",
		"http://10.1.2.3/s3cret":                     "",
		"http://192.168.0.1/s3cret":                  "",
		"https://[fd00::1]/s3cret":                   "",
	} {
		_, err := New(Options{AnyAccount: true, API: &APIOptions{IngressURL: raw}})
		if rule == "" {
			assert.NoError(t, err, raw)

			continue
		}
		require.ErrorIs(t, err, ErrInvalidAPIOptions, raw)
		assert.ErrorContains(t, err, "IngressURL: "+rule, raw)
		assert.NotContains(t, err.Error(), webhookurltest.Secret)
	}
}

// An address that an earlier version took and saved is held back and
// reported. It does not stop the start, the other targets work, and the file
// keeps the row.
func TestStateFileKeepsAnAddressThatMayBeReadAsAnother(t *testing.T) {
	for _, tc := range webhookurltest.Refused {
		if u, err := url.Parse(tc.URL); err != nil || u.Host == "" || !utf8.ValidString(tc.URL) {
			continue // no version has saved it: JSON is UTF-8
		}
		t.Run(tc.Name, func(t *testing.T) {
			opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
			r := newAPIRelay(t, opts)
			fakeTargets(t, r)
			for _, raw := range []string{"https://one.example/", "https://two.example/"} {
				rec := call(t, r.APIHandler(), http.MethodPost, pathTargets, adminSecret, `{"url":"`+raw+`"}`)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}
			state, err := os.ReadFile(opts.StateFile)
			require.NoError(t, err)
			quoted, err := json.Marshal(tc.URL)
			require.NoError(t, err)
			edited := strings.Replace(string(state), `"https://two.example/"`, string(quoted), 1)
			require.NotEqual(t, string(state), edited)
			require.NoError(t, os.WriteFile(opts.StateFile, []byte(edited), 0o600))

			var log errs
			opts.IngressURL = "https://relay.example/hook"
			r, err = New(Options{Accounts: []string{"jar"}, OnError: log.add, API: &opts})
			require.NoError(t, err)

			assert.Equal(t, []string{"one.example"}, wantedHosts(r))
			saved := savedTargets(t, r)
			require.Len(t, saved, 2)
			assert.Equal(t, tc.URL, saved[1].URL)
			assert.False(t, saved[1].Paused, "its owner has not paused it")
			assert.Equal(t, 1, strings.Count(log.text(), "\n"), "one report")
			assert.Contains(t, log.text(), saved[1].ID)
			assert.NotContains(t, log.text(), webhookurltest.Secret)
		})
	}
}
