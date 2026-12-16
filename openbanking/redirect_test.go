package openbanking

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
	certPEM, keyPEM := selfSignedPEM(t)
	mtls, err := NewMTLSHTTPClient(MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM})
	require.NoError(t, err)

	configs := map[string]func(srv *httptest.Server) []monobank.Option{
		"default client": func(*httptest.Server) []monobank.Option { return nil },
		"WithHTTPClient": func(srv *httptest.Server) []monobank.Option {
			return []monobank.Option{monobank.WithHTTPClient(srv.Client())}
		},
		"NewMTLSHTTPClient": func(*httptest.Server) []monobank.Option {
			return []monobank.Option{monobank.WithHTTPClient(mtls)}
		},
	}
	for name, cfg := range configs {
		t.Run(name, func(t *testing.T) {
			srv, reached := redirectingServer(t)
			c := New(append([]monobank.Option{monobank.WithBaseURL(srv.URL)}, cfg(srv)...)...)

			_, err := c.CreateConsent(context.Background(), &CreateConsentRequest{},
				InitiationOptions{PSU: PSU{ID: "UA000000000000000000000000000", IDType: "IBAN", IPAddress: "192.0.2.1"}})
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusTemporaryRedirect, apiErr.StatusCode)
			assert.False(t, reached.Load(), "the redirect target must not be contacted")
		})
	}
}

// The client from NewMTLSHTTPClient stops at a 3xx on its own, also
// when used without monobank.Client.
func TestNewMTLSHTTPClient_doesNotFollowRedirects(t *testing.T) {
	certPEM, keyPEM := selfSignedPEM(t)
	mtls, err := NewMTLSHTTPClient(MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM})
	require.NoError(t, err)
	srv, reached := redirectingServer(t)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, strings.NewReader(`{}`))
	require.NoError(t, err)
	resp, err := mtls.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.False(t, reached.Load(), "the redirect target must not be contacted")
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
