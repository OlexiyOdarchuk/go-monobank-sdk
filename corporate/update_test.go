package corporate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateCompany(t *testing.T) {
	email, phone, permissions, empty := "test@example.org", "12345678", "spj", ""
	for _, tc := range []struct {
		in   UpdateCompanyRequest
		body string
	}{
		{UpdateCompanyRequest{Phone: &phone, Email: &email, Logo: []byte("png"), Permissions: &permissions},
			`{"phone":"12345678","email":"test@example.org","logo":"cG5n","permissions":"spj"}`},
		{UpdateCompanyRequest{RemoveLogo: true}, `{"removeLogo":true}`},
		{UpdateCompanyRequest{Permissions: &empty}, `{"permissions":""}`},
	} {
		m := newSigningMaker(t)
		h, seen := verifyingServer(m, func(r *http.Request) string {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/personal/corp/update", r.URL.Path)
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Nil(t, r.Header.Values("X-Request-Id"))
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, tc.body, string(body))
			return `{"permissionsPending":"j"}`
		})
		c := newSignedClient(t, m.maker, h)
		out, err := c.UpdateCompany(context.Background(), &tc.in)
		require.NoError(t, err)
		assert.Equal(t, "j", out.PermissionsPending)
		require.Len(t, seen(), 1)
		assert.True(t, seen()[0].verified)
		assert.Equal(t, m.maker.KeyID, seen()[0].keyID)
		for _, printed := range []string{fmt.Sprintf("%#v", tc.in), tc.in.LogValue().String()} {
			assert.NotContains(t, printed, email)
			assert.NotContains(t, printed, phone)
		}
	}
}

func TestUpdateCompanyErrors(t *testing.T) {
	c := newErrorClient(t)
	out, err := c.UpdateCompany(context.Background(), nil)
	require.ErrorIs(t, err, ErrNilRequest)
	assert.Nil(t, out)
	out, err = c.UpdateCompany(context.Background(), &UpdateCompanyRequest{RemoveLogo: true})
	assertCorpAPIError(t, err)
	assert.Nil(t, out)
}
