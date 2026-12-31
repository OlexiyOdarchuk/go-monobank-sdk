package corporate

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// C2: the 200 body of GET /personal/auth/request is decoded.
func TestCheckAuthStatus(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want AccessStatus
	}{
		"with end and offer": {
			`{"validUntil":"2027-01-31T10:00:00Z","prolongStatus":"waitDecision"}`,
			AccessStatus{ValidUntil: time.Date(2027, 1, 31, 10, 0, 0, 0, time.UTC), ProlongStatus: ProlongWaitDecision},
		},
		"without end": {`{}`, AccessStatus{}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/personal/auth/request", r.URL.Path)
				_, _ = w.Write([]byte(tc.body))
			})

			got, err := c.CheckAuthStatus(context.Background(), "rq-1")
			require.NoError(t, err)
			assert.True(t, tc.want.ValidUntil.Equal(got.ValidUntil))
			assert.Equal(t, tc.want.ProlongStatus, got.ProlongStatus)
		})
	}
}

// A 200 whose body does not decode still means access is granted: the
// zero status comes back with an error that says so.
func TestCheckAuthStatus_unreadableBody(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":         `<html>ok</html>`,
		"wrong date":       `{"validUntil":"31.01.2027"}`,
		"wrong field type": `{"prolongStatus":5}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			})

			got, err := c.CheckAuthStatus(context.Background(), "rq-1")
			require.ErrorIs(t, err, ErrAccessStatusUnreadable)
			require.NotNil(t, got)
			assert.Equal(t, AccessStatus{}, *got)
			assert.Empty(t, AuthReasonOf(err))
		})
	}
}

func TestCheckAuthStatus_rejected(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errorDescription":"X-Request-Id rejected"}`))
	})

	got, err := c.CheckAuthStatus(context.Background(), "rq-1")
	require.Error(t, err)
	assert.Nil(t, got)
	assert.Equal(t, AuthReasonRejected, AuthReasonOf(err))
	assert.False(t, IsAuthPending(err))
}

// C12: X-Permissions goes out without repeats; sets the bank refuses
// fail before a request.
func TestAuth_permissions(t *testing.T) {
	for name, tc := range map[string]struct {
		perms []auth.Permission
		want  string
	}{
		"repeat dropped":        {[]auth.Permission{auth.PermSt, auth.PermPI, auth.PermSt}, "sp"},
		"letters in one":        {[]auth.Permission{"psf", auth.PermFOP}, "psf"},
		"single":                {[]auth.Permission{auth.PermPI}, "p"},
		"i alone":               {[]auth.Permission{"i"}, "i"},
		"i repeated":            {[]auth.Permission{"i", "i"}, "i"},
		"none, no header":       {nil, ""},
		"empty list, no header": {[]auth.Permission{}, ""},
		"unknown letter ok":     {[]auth.Permission{"S", "F", "A"}, "SFA"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newSigningMaker(t)
			var got []string
			c := newSignedClient(t, m.maker, func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Values("X-Permissions")
				_, _ = w.Write([]byte(`{"tokenRequestId":"rq","acceptUrl":"https://a"}`))
			})

			_, err := c.Auth(context.Background(), "", tc.perms...)
			require.NoError(t, err)
			if tc.want == "" {
				assert.Empty(t, got)

				return
			}
			assert.Equal(t, []string{tc.want}, got)
		})
	}
}

func TestAuth_permissionsRefused(t *testing.T) {
	for name, perms := range map[string][]auth.Permission{
		"i with s":     {"i", auth.PermSt},
		"i in one":     {"si"},
		"j needs body": {"j"},
		"j with s":     {auth.PermSt, "j"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
				t.Fatal("Auth must not reach the server")
			})

			_, err := c.Auth(context.Background(), "", perms...)
			require.ErrorIs(t, err, ErrInvalidPermissions)
		})
	}
}

// #379: a missing X-Permissions asks for every permission of the company,
// so an empty value never stands for "none": the caller has to pass no
// permissions at all. HTTP drops the spaces around a header value, so a
// blank one is empty too.
func TestAuth_emptyPermissionRefused(t *testing.T) {
	jars := AuthOptions{SendIDs: []string{testSendID}}
	for name, tc := range map[string]struct {
		opts  AuthOptions
		perms []auth.Permission
		index string
	}{
		"empty":                      {AuthOptions{}, []auth.Permission{""}, "permission 1 "},
		"blank":                      {AuthOptions{}, []auth.Permission{" \t"}, "permission 1 "},
		"empty first":                {AuthOptions{}, []auth.Permission{"", auth.PermSt}, "permission 1 "},
		"empty in the middle":        {AuthOptions{}, []auth.Permission{auth.PermSt, "", auth.PermPI}, "permission 2 "},
		"empty last":                 {AuthOptions{}, []auth.Permission{auth.PermSt, auth.PermPI, ""}, "permission 3 "},
		"blank last":                 {AuthOptions{}, []auth.Permission{auth.PermSt, " "}, "permission 2 "},
		"all empty":                  {AuthOptions{}, []auth.Permission{"", ""}, "permission 1 "},
		"empty with sendIds":         {jars, []auth.Permission{""}, "permission 1 "},
		"empty next to j, with jars": {jars, []auth.Permission{"j", ""}, "permission 2 "},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
				t.Error("nothing must reach the server")
			})

			tok, err := c.AuthWithOptions(context.Background(), "", tc.opts, tc.perms...)
			require.ErrorIs(t, err, ErrInvalidPermissions)
			assert.ErrorContains(t, err, tc.index)
			assert.Nil(t, tok)

			if len(tc.opts.SendIDs) > 0 {
				return
			}
			tok, err = c.Auth(context.Background(), "", tc.perms...)
			require.ErrorIs(t, err, ErrInvalidPermissions)
			assert.Nil(t, tok)
		})
	}
}

// C12: a callback must be an absolute http(s) URL with a host.
func TestAuth_callbackWithoutHost(t *testing.T) {
	for _, cb := range []string{"https://", "https:foo", "https:///path", "ftp://example.com/cb", "//example.com/cb", "example.com/cb"} {
		t.Run(cb, func(t *testing.T) {
			c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
				t.Fatal("Auth must not reach the server")
			})
			c.AllowInsecureCallback(true)

			_, err := c.Auth(context.Background(), cb, auth.PermSt)
			require.ErrorIs(t, err, ErrInvalidCallback)
		})
	}
}

type recordingMaker struct {
	stubMaker
	perms *[]auth.Permission
}

func (m recordingMaker) NewPermissions(p ...auth.Permission) auth.Authorizer {
	*m.perms = p

	return stubAuth{}
}

// C12: a caller's own CorpAuthMakerAPI gets the letters without repeats.
func TestAuth_permissionsToOwnMaker(t *testing.T) {
	var got []auth.Permission
	c := newSignedClient(t, recordingMaker{perms: &got}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tokenRequestId":"rq","acceptUrl":"https://a"}`))
	})

	_, err := c.Auth(context.Background(), "", "ps", auth.PermSt, auth.PermFOP)
	require.NoError(t, err)
	assert.Equal(t, []auth.Permission{"p", "s", "f"}, got)
}

// A status answer with an errCode is an error.
func TestCheckAuthStatus_errCode(t *testing.T) {
	statusOf := func(t *testing.T, body string) (*AccessStatus, error) {
		t.Helper()

		return newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }).
			CheckAuthStatus(t.Context(), "rq-1")
	}
	for _, body := range []string{`{"errCode":"X"}`, `{"errCode":"X","validUntil":"2026-05-01T00:00:00Z"}`, `{"prolongStatus":5,"errCode":7}`} {
		status, err := statusOf(t, body)
		var answer *monobank.APIError
		require.ErrorAs(t, err, &answer, body)
		require.NotErrorIs(t, err, ErrAccessStatusUnreadable, body)
		assert.Nil(t, status, body)
	}
	_, err := statusOf(t, `{"errCode":null,"validUntil":"2026-05-01T00:00:00Z"}`)
	require.NoError(t, err)
}
