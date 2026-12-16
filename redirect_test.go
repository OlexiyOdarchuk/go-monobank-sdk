package monobank

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// redirectingServer answers every request with status and a Location
// on another host (localhost instead of 127.0.0.1). The returned flag
// reports whether that host received a request.
func redirectingServer(t *testing.T, status int) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(other.Close)
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) + "/next"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, status)
	}))
	t.Cleanup(srv.Close)

	return srv, &reached
}

func TestDo_doesNotFollowRedirects(t *testing.T) {
	rt := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		return http.DefaultTransport.RoundTrip(r)
	})
	configs := map[string]func(srv *httptest.Server) []Option{
		"default client": func(*httptest.Server) []Option { return nil },
		"WithHTTPClient": func(srv *httptest.Server) []Option { return []Option{WithHTTPClient(srv.Client())} },
		"WithHTTPClient and WithRoundTripper": func(srv *httptest.Server) []Option {
			return []Option{WithHTTPClient(srv.Client()), WithRoundTripper(rt)}
		},
		"WithRoundTripper": func(*httptest.Server) []Option {
			return []Option{WithHTTPDoer(doerOnly{}), WithRoundTripper(rt)}
		},
	}
	for name, cfg := range configs {
		for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				t.Run(name+"/"+http.StatusText(status)+"/"+method, func(t *testing.T) {
					srv, reached := redirectingServer(t, status)
					opts := append([]Option{WithBaseURL(srv.URL), WithAuth(stubAuth{token: "tok"}), WithUnsafeRetries(false)},
						cfg(srv)...)
					c := New(opts...)

					req, _ := http.NewRequest(method, "/personal/client-info", strings.NewReader(`{"a":1}`))
					err := c.Do(req, nil)

					var apiErr *APIError
					require.ErrorAs(t, err, &apiErr)
					assert.Equal(t, status, apiErr.StatusCode)
					assert.False(t, reached.Load(), "the redirect target must not be contacted")
				})
			}
		}
	}
}

func TestWithHTTPClient_leavesCallerClientUnchanged(t *testing.T) {
	custom := &http.Client{Timeout: 7 * time.Second}
	c := New(WithHTTPClient(custom))

	assert.Nil(t, custom.CheckRedirect, "the caller's client is not modified")
	hc, ok := c.http.(*http.Client)
	require.True(t, ok)
	assert.NotSame(t, custom, hc)
	assert.Equal(t, 7*time.Second, hc.Timeout)
	assert.NotNil(t, hc.CheckRedirect)
}

// doerOnly is an HTTPDoer that is not an *http.Client, so that
// WithRoundTripper has to build a client of its own.
type doerOnly struct{}

func (doerOnly) Do(*http.Request) (*http.Response, error) { return nil, http.ErrNotSupported }
