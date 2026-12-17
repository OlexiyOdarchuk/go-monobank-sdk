package jar_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

func TestClient_doesNotFollowRedirects(t *testing.T) {
	calls := map[string]func(c *jar.Client) error{
		"ByLongID": func(c *jar.Client) error {
			_, err := c.ByLongID(context.Background(), "jar-id")
			return err
		},
		"ByShortID": func(c *jar.Client) error {
			_, err := c.ByShortID(context.Background(), "client-id")
			return err
		},
	}
	clients := map[string]func() (*http.Client, *atomic.Bool){
		"default client": func() (*http.Client, *atomic.Bool) { return nil, nil },
		"WithHTTPClient": func() (*http.Client, *atomic.Bool) { return &http.Client{}, nil },
		"WithHTTPClient with CheckRedirect": func() (*http.Client, *atomic.Bool) {
			var asked atomic.Bool
			return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
				asked.Store(true)
				return nil
			}}, &asked
		},
	}
	statuses := []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	}
	for _, status := range statuses {
		for cname, mk := range clients {
			for name, call := range calls {
				t.Run(fmt.Sprintf("%d/%s/%s", status, cname, name), func(t *testing.T) {
					srv, reached := redirectingServer(t, status)
					opts := []jar.Option{jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL)}
					custom, asked := mk()
					hadPolicy := custom != nil && custom.CheckRedirect != nil
					if custom != nil {
						opts = append(opts, jar.WithHTTPClient(custom))
					}
					c, err := jar.New(opts...)
					require.NoError(t, err)

					var apiErr *jar.APIError
					require.ErrorAs(t, call(c), &apiErr)
					assert.Equal(t, status, apiErr.StatusCode)
					assert.False(t, reached.Load(), "the redirect target must not be contacted")
					if custom != nil {
						assert.Equal(t, hadPolicy, custom.CheckRedirect != nil, "the caller's client is not modified")
					}
					if asked != nil {
						assert.False(t, asked.Load(), "the caller's CheckRedirect is not consulted")
					}
				})
			}
		}
	}
}

// redirectingServer answers every request with status and a Location
// on another host (localhost instead of 127.0.0.1). The flag reports
// whether that host received a request.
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
