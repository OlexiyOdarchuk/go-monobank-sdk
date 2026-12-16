package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestClient_doesNotFollowRedirects(t *testing.T) {
	call := func(c *Client) error { return errOf(c.ClientInfo(context.Background(), "req-1")) }
	for name, withClient := range map[string]bool{"default client": false, "WithHTTPClient": true} {
		t.Run(name, func(t *testing.T) {
			srv, reached := redirectingServer(t)
			opts := []monobank.Option{monobank.WithBaseURL(srv.URL)}
			if withClient {
				opts = append(opts, monobank.WithHTTPClient(srv.Client()))
			}
			c := mustNew(t, opts...)

			var apiErr *monobank.APIError
			require.ErrorAs(t, call(c), &apiErr)
			assert.Equal(t, http.StatusTemporaryRedirect, apiErr.StatusCode)
			assert.False(t, reached.Load(), "the redirect target must not be contacted")
		})
	}
}

func mustNew(t *testing.T, opts ...monobank.Option) *Client {
	t.Helper()
	c, err := New(stubMaker{}, opts...)
	require.NoError(t, err)

	return c
}

// redirectingServer answers every request with a 307 to another host
// (localhost instead of 127.0.0.1). The flag reports whether that host
// received a request.
func redirectingServer(t *testing.T) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(other.Close)
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) + "/next"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)

	return srv, &reached
}

// errOf drops a call's result, for tests that only need the error.
func errOf[T any](_ T, err error) error { return err }
