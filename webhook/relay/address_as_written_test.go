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
		_, err := New(Options{AnyAccount: true, Targets: []Target{{URL: tc.URL}}, API: &APIOptions{IngressURL: tc.URL}})
		assert.NoError(t, err, tc.Name)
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
