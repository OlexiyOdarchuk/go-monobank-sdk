package personal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The address is checked before the request, and a refusal does not
// repeat it: every refused address below carries "s3cret", as an
// address with a secret in it would.
func TestSetWebHook_address(t *testing.T) {
	tests := []struct {
		name, uri string
		want      error
	}{
		{"https with a path", "https://example.com/webhook/s3cret", nil},
		{"https with port and query", "https://example.com:8443/webhook?token=s3cret", nil},
		{"upper-case scheme", "HTTPS://example.com/s3cret", nil},
		{"http on localhost", "http://localhost:8080/s3cret", nil},
		{"http on 127.0.0.1", "http://127.0.0.1/s3cret", nil},
		{"http on 127.0.0.0/8", "http://127.1.2.3/s3cret", nil},
		{"http on ::1", "http://[::1]:8080/s3cret", nil},

		{"empty", "", ErrInvalidWebHook},
		{"spaces only", "  ", ErrInvalidWebHook},
		{"other blank characters only", "\t\r\n", ErrInvalidWebHook},

		{"http on a public host", "http://example.com/s3cret", ErrInsecureWebHook},
		{"http on a private address", "http://192.168.1.10/s3cret", ErrInsecureWebHook},
		{"http on the unspecified address", "http://0.0.0.0/s3cret", ErrInsecureWebHook},
		{"http on a name starting with localhost", "http://localhost.example.com/s3cret", ErrInsecureWebHook},

		{"no scheme", "example.com/s3cret", ErrInvalidWebHook},
		{"scheme-relative", "//example.com/s3cret", ErrInvalidWebHook},
		{"path only", "/webhook/s3cret", ErrInvalidWebHook},
		{"other scheme", "ftp://example.com/s3cret", ErrInvalidWebHook},
		{"opaque", "https:s3cret", ErrInvalidWebHook},
		{"no host", "https:///s3cret", ErrInvalidWebHook},
		{"port without a host", "https://:8443/s3cret", ErrInvalidWebHook},
		{"bad port", "https://example.com:s3cret/hook", ErrInvalidWebHook},
		{"bad escape", "https://example.com/s3cret%zz", ErrInvalidWebHook},
		{"control character", "https://example.com/s3cret\n", ErrInvalidWebHook},
		{"leading space", " https://example.com/s3cret", ErrInvalidWebHook},
		{"user", "https://s3cret@example.com/hook", ErrInvalidWebHook},
		{"user and password", "https://user:s3cret@example.com/hook", ErrInvalidWebHook},
		{"empty userinfo", "https://@example.com/s3cret", ErrInvalidWebHook},
		{"userinfo on loopback", "http://s3cret@localhost/hook", ErrInvalidWebHook},
		{"fragment", "https://example.com/hook#s3cret", ErrInvalidWebHook},
		{"empty fragment", "https://example.com/s3cret#", ErrInvalidWebHook},
		{"fragment on loopback", "http://127.0.0.1/hook#s3cret", ErrInvalidWebHook},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var sent []map[string]any
			c := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				mu.Lock()
				defer mu.Unlock()
				// Raw, so that a wrong field name cannot cancel out.
				sent = append(sent, body)
			})

			err := c.SetWebHook(context.Background(), tc.uri)

			mu.Lock()
			defer mu.Unlock()
			if tc.want == nil {
				require.NoError(t, err)
				assert.Equal(t, []map[string]any{{"webHookUrl": tc.uri}}, sent)

				return
			}
			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, sent)
			assert.NotContains(t, err.Error(), "s3cret")
			// url.Parse quotes its input in a *url.Error, so that error
			// must not be reachable through the chain either.
			var urlErr *url.Error
			assert.False(t, errors.As(err, &urlErr))
		})
	}
}

// #380: an empty address used to remove the webhook, so its refusal says
// what to call instead.
func TestSetWebHook_emptyNamesDeleteWebHook(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("nothing must reach the server")
	})

	for _, uri := range []string{"", " "} {
		err := c.SetWebHook(context.Background(), uri)
		require.ErrorIs(t, err, ErrInvalidWebHook)
		assert.ErrorContains(t, err, "empty")
		assert.ErrorContains(t, err, "DeleteWebHook")
	}
}
