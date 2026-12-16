package monobank

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pathAuth records the path it was asked to authorize, as the corporate
// signer does with r.URL.Path.
type pathAuth struct{ path *string }

func (a pathAuth) SetAuth(r *http.Request) error {
	*a.path = r.URL.Path

	return nil
}

// K7: the path of the base URL is a prefix of every request path, for a
// reverse proxy that routes by prefix.
func TestClient_Do_baseURLPathPrefixKept(t *testing.T) {
	for _, suffix := range []string{"/mono", "/mono/", "/a/b"} {
		t.Run(suffix, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.RequestURI()
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			var signed string
			c := New(WithBaseURL(srv.URL+suffix), WithHTTPClient(srv.Client()), WithAuth(pathAuth{&signed}))
			req, err := http.NewRequest(http.MethodGet, "/personal/client-info?x=1", http.NoBody)
			require.NoError(t, err)
			require.NoError(t, c.Do(req, nil))

			want := strings.TrimSuffix(suffix, "/") + "/personal/client-info?x=1"
			assert.Equal(t, want, got)
			// The proxy removes its prefix, so the bank checks a signature
			// over the path without it.
			assert.Equal(t, "/personal/client-info", signed)
		})
	}
}

// K7: a base URL without a path, or with only "/", behaves as before.
func TestClient_Do_baseURLWithoutPath(t *testing.T) {
	for _, suffix := range []string{"", "/"} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got = r.URL.RequestURI()
		}))
		c := New(WithBaseURL(srv.URL+suffix), WithHTTPClient(srv.Client()))
		req, err := http.NewRequest(http.MethodGet, "/personal/client-info", http.NoBody)
		require.NoError(t, err)
		require.NoError(t, c.Do(req, nil))
		srv.Close()
		assert.Equal(t, "/personal/client-info", got, "suffix %q", suffix)
	}
}

// K7: escaped path segments (url.PathEscape of a caller's id) stay
// escaped after the prefix is added.
func TestClient_Do_baseURLPrefixKeepsEscaping(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.URL.EscapedPath()
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL+"/mono"), WithHTTPClient(srv.Client()))
	req, err := http.NewRequest(http.MethodGet, "/ext/v1/accounts/a%2Fb", http.NoBody)
	require.NoError(t, err)
	require.NoError(t, c.Do(req, nil))
	assert.Equal(t, "/mono/ext/v1/accounts/a%2Fb", got)
}

// K7: with a prefix, the error string still carries no account id.
func TestClient_Do_baseURLPrefixErrorRedacted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL+"/mono"), WithHTTPClient(srv.Client()))
	req, err := http.NewRequest(http.MethodGet, "/personal/statement/kKGVoZuHWzqVoZuH/1700000000", http.NoBody)
	require.NoError(t, err)
	err = c.Do(req, nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "kKGVoZuHWzqVoZuH")
	assert.NotContains(t, err.Error(), "1700000000")
	assert.Contains(t, err.Error(), "/mono/personal/statement/")
}
