package corporate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestGrants(t *testing.T) {
	const cursor = "opaque+/=& ?%"
	const first = `{"grants":[{"requestIdMask":"abcd…wxyz","name":"client-name","permissions":"pj","sendIds":["private-id"],"grantedAt":"2026-05-01T09:00:00Z","expiresAt":null}],"nextCursor":"opaque+/=& ?%"}`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/personal/corp/grants", r.URL.Path)
		assert.Empty(t, r.Header.Values("X-Request-Id"))
		if r.URL.RawQuery == "" {
			_, _ = w.Write([]byte(first))
			return
		}
		q := r.URL.Query()
		assert.Len(t, q, 2)
		assert.Equal(t, cursor, q.Get("cursor"))
		assert.Equal(t, "100", q.Get("limit"))
		_, _ = w.Write([]byte(`{"grants":[{"expiresAt":"2026-11-01T09:00:00Z"}],"nextCursor":null}`))
	})
	page, err := c.Grants(t.Context(), 0, "")
	require.NoError(t, err)
	require.Len(t, page.Grants, 1)
	require.NotNil(t, page.NextCursor)
	wire, err := json.Marshal(page)
	require.NoError(t, err)
	assert.JSONEq(t, first, string(wire))
	for _, v := range []any{page, page.Grants, page.Grants[0]} {
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("page", "data", v)
		fmt.Fprintf(&buf, "%+v %#v", v, v)
		for _, s := range []string{cursor, "client-name", "private-id", "abcd"} {
			assert.NotContains(t, buf.String(), s)
		}
	}
	last, err := c.Grants(t.Context(), 100, *page.NextCursor)
	require.NoError(t, err)
	assert.Nil(t, last.NextCursor)
	require.Len(t, last.Grants, 1)
	require.NotNil(t, last.Grants[0].ExpiresAt)
	assert.Equal(t, "2026-11-01T09:00:00Z", *last.Grants[0].ExpiresAt)
}

func TestGrantsErrors(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "limit=1", r.URL.RawQuery)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"errorDescription":"too many requests"}`))
	})
	for _, limit := range []int{-1, 101} {
		out, err := c.Grants(t.Context(), limit, "")
		require.ErrorIs(t, err, ErrInvalidGrantLimit)
		assert.Nil(t, out)
	}
	out, err := c.Grants(t.Context(), 1, "")
	assert.Nil(t, out)
	require.ErrorIs(t, err, monobank.ErrTooManyRequests)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
}

func TestGrantsRejectsBlankCursor(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("blank cursor reached the bank") })
	out, err := c.Grants(t.Context(), 0, " \t\u00a0")
	require.ErrorIs(t, err, ErrInvalidGrantCursor)
	assert.Nil(t, out)
}
