package monobank

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func httpClientOf(t *testing.T, c *Client) *http.Client {
	t.Helper()
	hc, ok := c.http.(*http.Client)
	require.True(t, ok, "c.http is %T", c.http)

	return hc
}

// K13: the built-in client bounds every attempt, so a stuck connection
// does not hang a call without a deadline.
func TestNew_defaultTimeout(t *testing.T) {
	hc := httpClientOf(t, new(New()))
	assert.Equal(t, defaultTimeout, hc.Timeout)
	// The transport stays http.DefaultTransport (nil), which already
	// bounds dialing and the TLS handshake.
	assert.Nil(t, hc.Transport)
}

// K13: WithRoundTripper keeps the default timeout, also when it has to
// build a new client.
func TestWithRoundTripper_keepsDefaultTimeout(t *testing.T) {
	rt := roundTripperFunc(func(*http.Request) (*http.Response, error) { return nil, nil })

	assert.Equal(t, defaultTimeout, httpClientOf(t, new(New(WithRoundTripper(rt)))).Timeout)

	other := doerFunc(func(*http.Request) (*http.Response, error) { return nil, nil })
	assert.Equal(t, defaultTimeout, httpClientOf(t, new(New(WithHTTPDoer(other), WithRoundTripper(rt)))).Timeout)
}

// K13: a caller's own *http.Client keeps its timeout, including none.
func TestWithHTTPClient_keepsCallerTimeout(t *testing.T) {
	assert.Equal(t, time.Duration(0), httpClientOf(t, new(New(WithHTTPClient(&http.Client{})))).Timeout)
	assert.Equal(t, 5*time.Second, httpClientOf(t, new(New(WithHTTPClient(&http.Client{Timeout: 5 * time.Second})))).Timeout)
}
