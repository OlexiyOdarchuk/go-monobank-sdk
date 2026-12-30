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

// The signature calls send an id as given; RevokeGrant has its own rule.
func TestBlankRequestIDs_surroundingSpacesAreSent(t *testing.T) {
	const id = " a b "
	for _, tc := range requestIDCalls[1:] {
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

// RevokeGrant takes the request id of X-Request-Id, so, as monobank-rs, it
// refuses one with spaces at its ends or a control character.
func TestRevokeGrant_requestIDForm(t *testing.T) {
	var sent []any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sent = append(sent, body["requestId"])
		_, _ = w.Write([]byte(`{}`))
	})

	for _, id := range []string{
		" rid", "rid ", "\trid", "rid\n", "\u00a0rid", "rid\u3000",
		"r\x00id", "r\tid", "r\nid", "r\x1fid", "r\x7fid", "r\u0085id", "r\u009fid",
	} {
		_, err := c.RevokeGrant(t.Context(), id)
		require.ErrorIs(t, err, ErrEmptyID, "%q", id)
		require.EqualError(t, err,
			"corporate: empty identifier: requestID has spaces at its ends or control characters")
	}
	assert.Empty(t, sent, "requests sent")

	_, err := c.RevokeGrant(t.Context(), "r id")
	require.NoError(t, err)
	assert.Equal(t, []any{"r id"}, sent)
}
