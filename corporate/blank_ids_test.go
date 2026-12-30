package corporate

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
)

// requestIDCalls are the calls that put a request id into the query or
// the body.
var requestIDCalls = []struct {
	name  string
	query bool
	call  func(ctx context.Context, c *Client, id string) error
}{
	{"RevokeGrant", false, func(ctx context.Context, c *Client, id string) error {
		_, err := c.RevokeGrant(ctx, id)
		return err
	}},
	{"SignatureStatus", true, func(ctx context.Context, c *Client, id string) error {
		_, err := c.SignatureStatus(ctx, id)
		return err
	}},
	{"SignatureCancel", true, func(ctx context.Context, c *Client, id string) error {
		return c.SignatureCancel(ctx, id)
	}},
}

func TestBlankRequestIDs_refusedBeforeRequest(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })

	for _, tc := range requestIDCalls {
		for _, id := range pathidtest.Blank() {
			err := tc.call(t.Context(), c, id)
			require.ErrorIs(t, err, ErrEmptyID, "%s %q", tc.name, id)
			require.EqualError(t, err, "corporate: empty identifier: requestID")
		}
	}
}

func TestBlankRequestIDs_surroundingSpacesAreSent(t *testing.T) {
	const id = " a b "
	for _, tc := range requestIDCalls {
		t.Run(tc.name, func(t *testing.T) {
			var got []any
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.query {
					got = append(got, r.URL.Query().Get("requestId"))
				} else {
					var body map[string]any
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					got = append(got, body["requestId"])
				}
				_, _ = w.Write([]byte(`{}`))
			})

			require.NoError(t, tc.call(t.Context(), c, id))

			assert.Equal(t, []any{id}, got)
		})
	}
}
