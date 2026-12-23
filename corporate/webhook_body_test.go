package corporate

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The body is read as raw JSON, not through the SDK's own request type,
// so a wrong field name cannot cancel out. The spec calls the field
// webHookUrl, and an empty value deletes the webhook, so it has to be
// sent, not left out.
func TestSetWebHook_wireBody(t *testing.T) {
	for _, tc := range []struct{ name, uri, body string }{
		{"address", "https://example.com/hook", `{"webHookUrl":"https://example.com/hook"}`},
		{"empty address deletes the webhook", "", `{"webHookUrl":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/personal/corp/webhook", r.URL.Path)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Nil(t, r.Header.Values("X-Request-Id"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, tc.body, string(body))
			})

			require.NoError(t, c.SetWebHook(context.Background(), tc.uri))
		})
	}
}
