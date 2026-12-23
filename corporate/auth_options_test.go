package corporate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// testSendID is the sendId from the spec's example.
const testSendID = "jar/9FbwRMoYJt"

type authRequestSeen struct {
	body, contentType, callback string
	hasPermissions              bool
	deeplink                    []string
}

// authOptionsServer records the body and headers of each request and
// passes it on to the signature-checking server.
func authOptionsServer(t *testing.T, m signingMaker) (c *Client, seen func() []seenRequest, bodies func() []authRequestSeen) {
	t.Helper()
	h, seenFn := verifyingServer(m, func(*http.Request) string {
		return `{"tokenRequestId":"rq-j","acceptUrl":"https://mbnk.app/auth/rq-j"}`
	})
	var (
		mu  sync.Mutex
		got []authRequestSeen
	)
	c = newSignedClient(t, m.maker, func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		_, hasPerm := r.Header["X-Permissions"]
		mu.Lock()
		got = append(got, authRequestSeen{
			body:           string(b),
			contentType:    r.Header.Get("Content-Type"),
			callback:       r.Header.Get("X-Callback"),
			hasPermissions: hasPerm,
			deeplink:       r.Header.Values("X-Use-Deeplink"),
		})
		mu.Unlock()
		h(w, r)
	})

	return c, seenFn, func() []authRequestSeen {
		mu.Lock()
		defer mu.Unlock()

		return append([]authRequestSeen(nil), got...)
	}
}

// #111: "j" goes out with sendIds in the body, and X-Sign still covers
// X-Time + X-Permissions + path.
func TestAuthWithOptions_jarPermission(t *testing.T) {
	m := newSigningMaker(t)
	c, seen, bodies := authOptionsServer(t, m)

	tok, err := c.AuthWithOptions(context.Background(), "https://example.com/cb",
		AuthOptions{SendIDs: []string{testSendID, "jar/2xQwErTyUi", testSendID}},
		auth.PermSt, "j")
	require.NoError(t, err)
	assert.Equal(t, &TokenRequest{RequestID: "rq-j", AcceptURL: "https://mbnk.app/auth/rq-j"}, tok)

	s := seen()
	require.Len(t, s, 1)
	assert.Equal(t, urlPathAuth, s[0].path)
	assert.Equal(t, "sj", s[0].permissions)
	assert.Equal(t, m.maker.KeyID, s[0].keyID)
	assert.True(t, s[0].verified, "X-Sign does not verify")

	b := bodies()
	require.Len(t, b, 1)
	assert.JSONEq(t, `{"sendIds":["jar/9FbwRMoYJt","jar/2xQwErTyUi"]}`, b[0].body, "a repeated sendId is sent once")
	assert.Equal(t, "application/json", b[0].contentType)
	assert.Equal(t, "https://example.com/cb", b[0].callback)
}

// With no permissions the bank asks for all of the company's, which may
// include "j", so sendIds go to the bank without a local check.
func TestAuthWithOptions_sendIDsWithoutPermissions(t *testing.T) {
	m := newSigningMaker(t)
	c, seen, bodies := authOptionsServer(t, m)

	_, err := c.AuthWithOptions(context.Background(), "", AuthOptions{SendIDs: []string{testSendID}})
	require.NoError(t, err)

	require.Len(t, seen(), 1)
	assert.True(t, seen()[0].verified)
	b := bodies()
	require.Len(t, b, 1)
	assert.False(t, b[0].hasPermissions, "no X-Permissions header")
	assert.JSONEq(t, `{"sendIds":["jar/9FbwRMoYJt"]}`, b[0].body)
}

// Empty options send the same request as Auth: no body.
func TestAuthWithOptions_emptyOptionsSendNoBody(t *testing.T) {
	m := newSigningMaker(t)
	c, seen, bodies := authOptionsServer(t, m)

	_, err := c.AuthWithOptions(context.Background(), "", AuthOptions{}, auth.PermSt)
	require.NoError(t, err)
	_, err = c.Auth(context.Background(), "", auth.PermSt)
	require.NoError(t, err)

	b := bodies()
	require.Len(t, b, 2)
	for i := range b {
		assert.Empty(t, b[i].body)
		assert.Nil(t, b[i].deeplink)
		assert.True(t, seen()[i].verified)
	}
}

// #111: refused sets fail locally with ErrInvalidPermissions.
func TestAuthWithOptions_refused(t *testing.T) {
	jars := AuthOptions{SendIDs: []string{testSendID}}
	for name, tc := range map[string]struct {
		opts  AuthOptions
		perms []auth.Permission
	}{
		"j without sendIds":     {AuthOptions{}, []auth.Permission{"j"}},
		"j with empty sendIds":  {AuthOptions{SendIDs: []string{}}, []auth.Permission{auth.PermSt, "j"}},
		"sendIds without j":     {jars, []auth.Permission{auth.PermSt}},
		"sendIds with i":        {jars, []auth.Permission{"i"}},
		"j and i with sendIds":  {jars, []auth.Permission{"ij"}},
		"j in a combined value": {AuthOptions{}, []auth.Permission{"sj"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
				t.Fatal("AuthWithOptions must not reach the server")
			})

			_, err := c.AuthWithOptions(context.Background(), "", tc.opts, tc.perms...)
			require.ErrorIs(t, err, ErrInvalidPermissions)
		})
	}
}

// The callback check applies to AuthWithOptions too.
func TestAuthWithOptions_insecureCallback(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Fatal("AuthWithOptions must not reach the server")
	})

	_, err := c.AuthWithOptions(context.Background(), "http://example.com/cb",
		AuthOptions{SendIDs: []string{testSendID}}, "j")
	require.ErrorIs(t, err, ErrInsecureCallback)
}

// A 400 from the bank about sendIds comes back as an APIError.
func TestAuthWithOptions_bankRefusesSendIDs(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"invalid 'sendIds'"}`))
	})

	tok, err := c.AuthWithOptions(context.Background(), "", AuthOptions{SendIDs: []string{"jar/unknown"}}, "j")
	require.Error(t, err)
	assert.Nil(t, tok)
	var apiErr *monobank.APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, "invalid 'sendIds'", apiErr.ErrorDescription)
}

func TestAuthWithOptions_disableDeeplink(t *testing.T) {
	c, seen, bodies := authOptionsServer(t, newSigningMaker(t))
	_, err := c.AuthWithOptions(context.Background(), "", AuthOptions{DisableDeeplink: true}, auth.PermSt)
	require.NoError(t, err)
	b := bodies()
	require.Len(t, b, 1)
	assert.Equal(t, []string{"false"}, b[0].deeplink)
	assert.Empty(t, b[0].body)
	assert.True(t, seen()[0].verified)
}

func TestAuthWithOptions_disableDeeplinkWithJars(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "false", r.Header.Get("X-Use-Deeplink"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"sendIds":["jar/unknown"]}`, string(body))
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"invalid 'sendIds'"}`))
	})
	opts := AuthOptions{DisableDeeplink: true, SendIDs: []string{"jar/unknown"}}
	tok, err := c.AuthWithOptions(context.Background(), "", opts, "j")
	assert.Nil(t, tok)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
}
