package monobank

import (
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// init installs the accessor, since package undocopt cannot import this
// package to reach Client itself.
func init() { //nolint:gochecknoinits // see above
	undocopt.Changed = func(client any, baseURL string) undoc.Options { return client.(*Client).changed(baseURL) }
}

// changed is which of the settings that keep a report from being sent differ
// from those of a client that New makes for baseURL.
func (c *Client) changed(baseURL string) (opts undoc.Options) {
	if c.baseURL == nil || c.baseURL.String() != baseURL {
		opts |= undoc.OptBaseURL
	}
	if c.allowInsecureBaseURL {
		opts |= undoc.OptInsecureBaseURL
	}
	// Compared with a new client, not with fixed values, so that a change of
	// the default does not make every client a changed one.
	def, _ := New().http.(*http.Client)
	if h, ok := c.http.(*http.Client); !ok || h == nil || h.Transport != def.Transport || h.Timeout != def.Timeout || h.Jar != def.Jar {
		opts |= undoc.OptHTTPClient
	}

	return opts
}
