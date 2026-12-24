package corporate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #401: an update that changes nothing, and an empty permission set, are
// refused before a request is signed or sent. The spec sends permissions as
// the full desired set, one character per permission, and removed ones stop
// at once, so an empty value would remove every permission.
func TestUpdateCompany_refused(t *testing.T) {
	const (
		nothing = "corporate: invalid company update: nothing to change, set at least one field"
		perms   = "corporate: invalid company update: Permissions is empty or blank, " +
			"which would remove every permission; leave it nil to keep them"
	)
	var requests atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{}`))
	})
	empty, blank, set := "", " \t", "ps"
	email := "test@example.org"
	for name, tc := range map[string]struct {
		in   UpdateCompanyRequest
		text string
	}{
		"nothing set":                   {UpdateCompanyRequest{}, nothing},
		"empty logo slice":              {UpdateCompanyRequest{Logo: []byte{}}, nothing},
		"false removeLogo":              {UpdateCompanyRequest{RemoveLogo: false}, nothing},
		"empty permissions":             {UpdateCompanyRequest{Permissions: &empty}, perms},
		"blank permissions":             {UpdateCompanyRequest{Permissions: &blank}, perms},
		"empty permissions, email":      {UpdateCompanyRequest{Permissions: &empty, Email: &email}, perms},
		"empty permissions, removeLogo": {UpdateCompanyRequest{Permissions: &empty, RemoveLogo: true}, perms},
		"empty permissions, logo":       {UpdateCompanyRequest{Permissions: &empty, Logo: testPNG()}, perms},
		"blank permissions, set email":  {UpdateCompanyRequest{Permissions: &blank, Email: &set}, perms},
	} {
		t.Run(name, func(t *testing.T) {
			before := requests.Load()
			out, err := c.UpdateCompany(context.Background(), &tc.in)
			require.ErrorIs(t, err, ErrInvalidCompanyUpdate)
			assert.EqualError(t, err, tc.text) // the text holds no value
			assert.Nil(t, out)
			assert.Equal(t, before, requests.Load(), "a refused update must not be sent")
		})
	}
}

// The order of the checks: nil, then the logo (its size, then its
// type, see TestLogoType_orderOfChecks), then the rest, as in
// Register.
func TestUpdateCompany_refusalOrder(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("nothing must reach the server")
	})
	empty := ""

	_, err := c.UpdateCompany(context.Background(), nil)
	require.ErrorIs(t, err, ErrNilRequest)
	assert.NotErrorIs(t, err, ErrInvalidCompanyUpdate)

	_, err = c.UpdateCompany(context.Background(), &UpdateCompanyRequest{
		Logo: logoOfSize(MaxUpdateLogoBytes + 1), Permissions: &empty,
	})
	require.ErrorIs(t, err, ErrLogoTooLarge)
	assert.NotErrorIs(t, err, ErrInvalidCompanyUpdate)
}

// Every combination of the five fields: the empty one is refused, each
// other one goes out once with exactly the fields that were set. The
// permissions here are a valid set, so only the emptiness of the whole
// update decides.
func TestUpdateCompany_everyFieldCombination(t *testing.T) {
	const fields = 5
	email, phone, permissions := "test@example.org", "380671234567", "ps"
	var requests atomic.Int32
	var body []byte
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var err error
		body, err = io.ReadAll(r.Body)
		assert.NoError(t, err)
		_, _ = w.Write([]byte(`{}`))
	})

	for mask := range 1 << fields {
		var in UpdateCompanyRequest
		want := map[string]any{}
		if mask&1 != 0 {
			in.Email, want["email"] = &email, email
		}
		if mask&2 != 0 {
			in.Phone, want["phone"] = &phone, phone
		}
		if mask&4 != 0 {
			in.Logo, want["logo"] = testPNG(), testPNGBase64
		}
		if mask&8 != 0 {
			in.RemoveLogo, want["removeLogo"] = true, true
		}
		if mask&16 != 0 {
			in.Permissions, want["permissions"] = &permissions, permissions
		}

		before := requests.Load()
		out, err := c.UpdateCompany(context.Background(), &in)
		if mask == 0 {
			require.ErrorIs(t, err, ErrInvalidCompanyUpdate)
			assert.Nil(t, out)
			assert.Equal(t, before, requests.Load())

			continue
		}
		require.NoError(t, err, "mask %05b", mask)
		assert.Equal(t, before+1, requests.Load(), "mask %05b", mask)
		var got map[string]any
		require.NoError(t, json.Unmarshal(body, &got))
		assert.Equal(t, want, got, "mask %05b", mask)
	}
}
