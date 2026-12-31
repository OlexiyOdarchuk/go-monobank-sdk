package transport_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Only a redirect loses a Location that cannot be parsed, and not in the answer
// that the transport of the caller may keep.
func TestDo_location(t *testing.T) {
	const bad = "http://[::1"
	for name, tc := range map[string]struct {
		status         int
		location, want string
	}{
		"redirect":                {http.StatusFound, "http://127.0.0.1/next", "http://127.0.0.1/next"},
		"redirect, bad":           {http.StatusFound, bad, ""},
		"permanent redirect, bad": {http.StatusPermanentRedirect, bad, ""},
		"created, bad":            {http.StatusCreated, bad, bad},
		"not modified, bad":       {http.StatusNotModified, bad, bad},
	} {
		t.Run(name, func(t *testing.T) {
			kept := http.Header{"Location": {tc.location}}
			h := &http.Client{
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
				Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Header: kept, Body: http.NoBody, Request: r}, nil
				}),
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:1/x", http.NoBody)
			require.NoError(t, err)
			resp, err := transport.Do(h, req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tc.status, resp.StatusCode)
			assert.Equal(t, tc.want, resp.Header.Get("Location"))
			assert.Equal(t, tc.location, kept.Get("Location"))
		})
	}
}
