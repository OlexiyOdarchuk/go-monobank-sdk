package corporate

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateCompany(t *testing.T) {
	email, phone, permissions, empty := "test@example.org", "12345678", "spj", ""
	// An explicit empty email or phone is not refused: the spec gives the
	// update's email and phone no format, so the bank decides.
	for _, tc := range []struct {
		in   UpdateCompanyRequest
		body string
	}{
		{UpdateCompanyRequest{Phone: &phone, Email: &email, Logo: testPNG(), Permissions: &permissions},
			`{"phone":"12345678","email":"test@example.org","logo":"iVBORw0KGgo=","permissions":"spj"}`},
		{UpdateCompanyRequest{RemoveLogo: true}, `{"removeLogo":true}`},
		{UpdateCompanyRequest{Email: &empty}, `{"email":""}`},
		{UpdateCompanyRequest{Phone: &empty}, `{"phone":""}`},
		{UpdateCompanyRequest{Permissions: &permissions}, `{"permissions":"spj"}`},
		{UpdateCompanyRequest{Logo: testPNG()}, `{"logo":"iVBORw0KGgo="}`},
		{UpdateCompanyRequest{Email: &email}, `{"email":"test@example.org"}`},
		{UpdateCompanyRequest{Phone: &phone}, `{"phone":"12345678"}`},
		{UpdateCompanyRequest{Logo: testPNG(), RemoveLogo: true}, `{"logo":"iVBORw0KGgo=","removeLogo":true}`},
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

// The spec takes a new logo of up to 100 KB. A larger one is refused
// before the signed request goes out. The sizes are literal, so that
// the test also pins the value of MaxUpdateLogoBytes.
func TestUpdateCompany_logoSizeLimit(t *testing.T) {
	var requests atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{}`))
	})

	out, err := c.UpdateCompany(context.Background(), &UpdateCompanyRequest{Logo: logoOfSize(100 * 1024)})
	require.NoError(t, err)
	assert.NotNil(t, out)
	assert.EqualValues(t, 1, requests.Load())

	// The check comes before the request is built, so it also covers a
	// logo sent together with RemoveLogo.
	for _, in := range []UpdateCompanyRequest{
		{Logo: logoOfSize(100*1024 + 1)},
		{Logo: logoOfSize(200 * 1024), RemoveLogo: true},
	} {
		out, err = c.UpdateCompany(context.Background(), &in)
		require.ErrorIs(t, err, ErrLogoTooLarge)
		assert.Nil(t, out)
	}
	assert.EqualValues(t, 1, requests.Load(), "an oversized logo must not be sent")
}
