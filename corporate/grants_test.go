package corporate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"testing"
	"time"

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
	assert.Equal(t, &GrantsListResponse{
		Grants: GrantList{{
			RequestIDMask: "abcd…wxyz",
			Name:          "client-name",
			Permissions:   "pj",
			SendIDs:       []string{"private-id"},
			GrantedAt:     time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC),
		}},
		NextCursor: new(cursor),
	}, page)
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
	assert.Equal(t, time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), *last.Grants[0].ExpiresAt)
}

func TestGrantsDates(t *testing.T) {
	grants := func(t *testing.T, dates string) (*GrantsListResponse, error) {
		t.Helper()
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"grants":[{` + dates + `}],"nextCursor":null}`))
		})
		return c.Grants(t.Context(), 0, "")
	}

	t.Run("offset", func(t *testing.T) {
		const dates = `"grantedAt":"2026-05-01T12:00:00+03:00","expiresAt":"2026-11-01T11:00:00.5+02:00"`
		page, err := grants(t, dates)
		require.NoError(t, err)
		require.Len(t, page.Grants, 1)
		g := page.Grants[0]
		assert.True(t, g.GrantedAt.Equal(time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)), g.GrantedAt)
		require.NotNil(t, g.ExpiresAt)
		assert.True(t, g.ExpiresAt.Equal(time.Date(2026, 11, 1, 9, 0, 0, 500_000_000, time.UTC)), g.ExpiresAt)
		wire, err := json.Marshal(g)
		require.NoError(t, err)
		assert.JSONEq(t, `{"requestIdMask":"","name":"","permissions":"","sendIds":null,`+dates+`}`, string(wire))
	})
	t.Run("null", func(t *testing.T) {
		page, err := grants(t, `"grantedAt":"2026-05-01T09:00:00Z","expiresAt":null`)
		require.NoError(t, err)
		require.Len(t, page.Grants, 1)
		assert.Nil(t, page.Grants[0].ExpiresAt)
	})
	t.Run("missing", func(t *testing.T) {
		page, err := grants(t, `"grantedAt":"2026-05-01T09:00:00Z"`)
		require.NoError(t, err)
		require.Len(t, page.Grants, 1)
		require.NotNil(t, page.Grants[0].ExpiresAt, "only null means no expiry")
		assert.True(t, page.Grants[0].ExpiresAt.IsZero())
	})
}

// The time of the grant is for display, so a value that cannot be read must
// not cost the caller the page.
func TestGrantsUnreadableGrantedAt(t *testing.T) {
	for name, field := range map[string]string{
		"missing":           ``,
		"null":              `"grantedAt":null,`,
		"number":            `"grantedAt":1777626000,`,
		"object":            `"grantedAt":{"seconds":1777626000},`,
		"array":             `"grantedAt":["2026-05-01T09:00:00Z"],`,
		"bool":              `"grantedAt":true,`,
		"empty string":      `"grantedAt":"",`,
		"other format":      `"grantedAt":"01.05.2026",`,
		"date without time": `"grantedAt":"2026-05-01",`,
		"time without zone": `"grantedAt":"2026-05-01T09:00:00",`,
		"impossible date":   `"grantedAt":"2026-02-30T09:00:00Z",`,
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"grants":[{"requestIdMask":"abcd…wxyz","name":"first",` +
					`"permissions":"pj","sendIds":["id"],` + field +
					`"expiresAt":"2026-11-01T09:00:00Z","unknown":{"a":1}},` +
					`{"name":"second","grantedAt":"2026-05-01T12:00:00+03:00","expiresAt":null}],` +
					`"nextCursor":"next"}`))
			})
			page, err := c.Grants(t.Context(), 0, "")
			require.NoError(t, err)
			require.Len(t, page.Grants, 2)
			assert.Equal(t, GrantInfo{
				RequestIDMask: "abcd…wxyz",
				Name:          "first",
				Permissions:   "pj",
				SendIDs:       []string{"id"},
				ExpiresAt:     new(time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)),
				ExpiresAtText: "2026-11-01T09:00:00Z",
			}, page.Grants[0])
			assert.True(t, page.Grants[0].GrantedAt.IsZero())
			second := page.Grants[1]
			assert.Equal(t, "second", second.Name)
			assert.True(t, second.GrantedAt.Equal(time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)), second.GrantedAt)
			assert.Equal(t, new("next"), page.NextCursor)
		})
	}
}

// One field of another type does not cost the caller the grant.
func TestGrantsFieldsOfOtherTypes(t *testing.T) {
	c := answering(t, `{"grants":[{"requestIdMask":{},"name":1,"permissions":["p"],"sendIds":"id","grantedAt":1,"expiresAt":null},
		{"requestIdMask":"m","name":"n","permissions":"p","sendIds":["a",7],"expiresAt":null}],"nextCursor":"next"}`)
	page, err := c.Grants(t.Context(), 0, "")
	require.NoError(t, err)
	assert.Equal(t, GrantList{
		{Name: "1"},
		{RequestIDMask: "m", Name: "n", Permissions: "p", SendIDs: []string{"a", "7"}},
	}, page.Grants)
	assert.Equal(t, new("next"), page.NextCursor)
}

// A row that is not an object is not a grant, least of all one without an end.
func TestGrantsUnreadableRows(t *testing.T) {
	for _, row := range []string{`null`, `"secret"`, `1`, `[]`, `true`} {
		page, err := answering(t, `{"grants":[{"name":"a","expiresAt":null},`+row+`,{"name":"c","expiresAt":null}],"nextCursor":"next"}`).Grants(t.Context(), 0, "")
		require.ErrorIs(t, err, ErrGrantsUnreadable, row)
		assert.ErrorContains(t, err, "row 2 of 3", row)
		assert.NotContains(t, err.Error(), "secret")
		require.NotNil(t, page)
		assert.Equal(t, GrantList{{Name: "a"}, {Name: "c"}}, page.Grants)
		assert.Equal(t, new("next"), page.NextCursor)
	}
	_, err := answering(t, `{"grants":[null,{},null]}`).Grants(t.Context(), 0, "")
	require.ErrorContains(t, err, "row 1 of 3")
	require.ErrorContains(t, err, "row 3 of 3")
}

// Taken for the last page, such a page would hide the rest of the list.
func TestGrantsUnreadableCursor(t *testing.T) {
	page, err := answering(t, `{"grants":[{"name":"a","expiresAt":null}],"nextCursor":["secret"]}`).Grants(t.Context(), 0, "")
	require.ErrorIs(t, err, ErrGrantsUnreadable)
	assert.ErrorContains(t, err, "nextCursor")
	assert.NotContains(t, err.Error(), "secret")
	require.NotNil(t, page)
	assert.Equal(t, GrantList{{Name: "a"}}, page.Grants)
	assert.Nil(t, page.NextCursor)
}

// The spec requires the list; an empty one is [].
func TestGrantsWithoutAList(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"grants":null}`, `{"nextCursor":"next"}`} {
		page, err := answering(t, body).Grants(t.Context(), 0, "")
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, body)
		assert.Nil(t, page)
	}
	page, err := answering(t, `{"grants":[]}`).Grants(t.Context(), 0, "")
	require.NoError(t, err)
	assert.Empty(t, page.Grants)
}

// The loop from the README ends on a blank cursor as it does on null.
func TestGrantsBlankNextCursor(t *testing.T) {
	for _, next := range []string{`null`, `""`, `" \t"`} {
		t.Run(next, func(t *testing.T) {
			var requests int
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				requests++
				if requests == 1 {
					_, _ = w.Write([]byte(`{"grants":[],"nextCursor":"second"}`))
					return
				}
				_, _ = w.Write([]byte(`{"grants":[],"nextCursor":` + next + `}`))
			})
			page, err := c.Grants(t.Context(), 0, "")
			require.NoError(t, err)
			require.NotNil(t, page.NextCursor)
			page, err = c.Grants(t.Context(), 0, *page.NextCursor)
			require.NoError(t, err)
			assert.Nil(t, page.NextCursor)
		})
	}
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
