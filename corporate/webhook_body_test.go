package corporate

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The body is read as raw JSON, not through the SDK's own request type,
// so a wrong field name cannot cancel out. The spec calls the field
// webHookUrl, and an empty value deletes the webhook, so it has to be
// sent, not left out.
func TestWebHook_wireBody(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*Client) error
		body string
	}{
		{"SetWebHook", func(c *Client) error {
			return c.SetWebHook(context.Background(), "https://example.com/hook")
		}, `{"webHookUrl":"https://example.com/hook"}`},
		{"DeleteWebHook", func(c *Client) error {
			return c.DeleteWebHook(context.Background())
		}, `{"webHookUrl":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/personal/corp/webhook", r.URL.Path)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Nil(t, r.Header.Values("X-Request-Id"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, tc.body, string(body))
			})

			require.NoError(t, tc.call(c))
			assert.Equal(t, 1, calls)
		})
	}
}

func TestDeleteWebHook_bankError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errorDescription":"Forbidden"}`))
	})

	err := c.DeleteWebHook(context.Background())
	require.ErrorIs(t, err, monobank.ErrForbidden)
}
