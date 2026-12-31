package corporate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurltest"
)

// Every method that takes an address refuses one that may be read as
// another, and sends any other byte for byte. A callback address must be
// ASCII as well.
func TestAddressIsSentAsWrittenOrRefused(t *testing.T) {
	for name, m := range map[string]struct {
		invalid   error
		asciiOnly bool
		call      func(c *Client, uri string) error
	}{
		"SetWebHook": {ErrInvalidWebHook, false, func(c *Client, uri string) error {
			return c.SetWebHook(context.Background(), uri)
		}},
		"Auth": {ErrInvalidCallback, true, func(c *Client, uri string) error {
			_, err := c.Auth(context.Background(), uri, auth.PermSt)

			return err
		}},
		"SignatureCreate": {ErrInvalidSignatureRequest, true, func(c *Client, uri string) error {
			_, err := c.SignatureCreate(context.Background(),
				&SignatureCreateRequest{Documents: []Document{goodDocument()}, CallbackURL: uri})

			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			sent := make(chan string, 8) // the server sends on its own goroutine
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				var body struct{ WebHookURL, CallbackURL string }
				if len(raw) > 0 {
					assert.NoError(t, json.Unmarshal(raw, &body))
				}
				sent <- body.WebHookURL + body.CallbackURL + r.Header.Get("X-Callback")
				_, _ = w.Write([]byte(`{"requestId":"1","deeplink":"https://mbnk.app/x","tokenRequestId":"1","acceptUrl":"https://mbnk.app/x"}`))
			})
			for _, tc := range webhookurltest.Refused {
				rule := tc.Rule
				if m.asciiOnly && strings.ContainsFunc(tc.URL, func(r rune) bool { return r >= utf8.RuneSelf }) {
					rule = "outside ASCII"
				}
				err := m.call(c, tc.URL)
				require.ErrorIs(t, err, m.invalid, tc.Name)
				assert.ErrorContains(t, err, rule, tc.Name)
				assert.NotContains(t, err.Error(), webhookurltest.Secret, tc.Name)
			}
			assert.Empty(t, sent)

			allowed := webhookurltest.Allowed
			if !m.asciiOnly {
				allowed = slices.Concat(allowed, webhookurltest.AllowedNonASCII)
			}
			for _, tc := range allowed {
				require.NoError(t, m.call(c, tc.URL), tc.Name)
				require.Len(t, sent, 1, tc.Name)
				assert.Equal(t, tc.URL, <-sent, tc.Name)
			}
		})
	}
}
