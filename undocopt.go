package monobank

import (
	"io"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// init installs the accessor, since package undocopt cannot import this
// package to reach Client itself.
func init() { //nolint:gochecknoinits // see above
	undocopt.Of = func(client any) *func() *undocopt.Package { return &client.(*Client).undocumented }
	undocopt.SetBaseURL = func(client any, uri string) {
		c := client.(*Client)
		c.SetBaseURL(uri)
		c.baseURLSet = false
	}
	undocopt.Changed = func(client any, baseURL string) undoc.Options { return client.(*Client).changed(baseURL) }
}

// changed is which of the settings that keep a report from being sent differ
// from those of a client that New makes for baseURL. A base URL that the
// application gave is a changed one, also when it is the same.
func (c *Client) changed(baseURL string) (opts undoc.Options) {
	if c.baseURLSet || c.baseURL == nil || c.baseURL.String() != baseURL {
		opts |= undoc.OptBaseURL
	}
	if c.allowInsecureBaseURL {
		opts |= undoc.OptInsecureBaseURL
	}
	// Compared with a new client, not with fixed values, so that a change of
	// the default does not make every client a changed one.
	def, _ := New().http.(*http.Client)
	if h, ok := c.http.(*http.Client); !ok || h == nil || h.Transport != def.Transport || transport.Replaced() || h.Timeout != def.Timeout || h.Jar != def.Jar {
		opts |= undoc.OptHTTPClient
	}

	return opts
}

// options are the names of the options that the client was made with, for a
// report; baseURL is that of its API.
func (c *Client) options(baseURL string) undoc.Options {
	opts := c.changed(baseURL)
	def := retry.Default
	for opt, set := range map[undoc.Options]bool{
		undoc.OptRetry: c.retry.MaxAttempts != def.MaxAttempts || c.retry.BaseDelay != def.BaseDelay ||
			c.retry.MaxDelay != def.MaxDelay,
		undoc.OptUnsafeRetries:   c.unsafeRetries,
		undoc.OptRateLimiter:     c.limiter != nil,
		undoc.OptLogger:          c.logger != nil,
		undoc.OptRequestHook:     c.onReq != nil,
		undoc.OptResponseHook:    c.onResp != nil,
		undoc.OptMaxResponseSize: c.maxBody != 0,
		undoc.OptUserAgent:       c.userAgent != "",
	} {
		if set {
			opts |= opt
		}
	}

	return opts
}

// answered keeps the answer resp of the last attempt, of which the client or
// its package may have something to report. route is the request's URL
// without the path of the base URL.
func (p *progress) answered(c *Client, req *http.Request, route *url.URL, resp *http.Response) {
	if p.seen == nil {
		return
	}
	attempt := p.attempt
	p.seen.Set(undocopt.Response{
		Package: c.undocumented, Logger: c.logger, Method: req.Method, Path: route.EscapedPath(), Status: resp.StatusCode,
		Parts: func(pkg *undocopt.Package) undoc.SeenParts {
			s := undoc.SeenParts{
				Options: c.options(pkg.BaseURL), Attempt: attempt, Query: route.Query(),
				Header: resp.Header,
			}
			if req.GetBody != nil {
				if body, err := req.GetBody(); err == nil {
					s.RequestBody, _ = io.ReadAll(body)
					_ = body.Close()
				}
			}

			return s
		},
	})
}
