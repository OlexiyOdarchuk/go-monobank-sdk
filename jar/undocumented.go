package jar

import (
	"net/http"
	"net/url"
	"reflect"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
)

// undocumented is what the package knows of its answers, for the reports of
// undocumented API behaviour. Neither endpoint has a published spec, so only an
// answer that the call cannot use is one: not a status, nor an error body.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	r := undoc.NewRegistry()
	// Known fields that the results leave out.
	r.Unread(reflect.TypeFor[infoAnswer](), "blago")
	r.Unread(reflect.TypeFor[sendAnswer](), "Ps", "caption", "clientType", "config", "googleApplePay", "isReplenishable", "jarType", "rate")

	return &undocopt.Package{
		Client: undoc.ClientJar, Models: r,
		Requests: map[string]reflect.Type{"POST /api/handler": reflect.TypeFor[shortIDRequest]()},
	}
})

// ReadsAs says which type a report gives.
func (*optional[T]) ReadsAs() reflect.Type { return reflect.TypeFor[T]() }

// ReadsAs says which type a report gives.
func (*sentCurrency) ReadsAs() reflect.Type { return reflect.TypeFor[int]() }

// answered gives seen the answer resp to the request at path with body.
func (c *Client) answered(seen *undocopt.Answer, resp *http.Response, method, path string, body []byte, attempt int) {
	seen.Set(undocopt.Response{
		Package: undocumented, Method: method, Path: path, Status: resp.StatusCode,
		Parts: func(*undocopt.Package) undoc.SeenParts {
			return undoc.SeenParts{Options: c.options(), Attempt: attempt, Header: resp.Header, RequestBody: body}
		},
	})
}

// options are the names of the options that the client was made with.
func (c *Client) options() (opts undoc.Options) {
	// Compared with a new client, not with fixed values, so that a change of
	// the default does not make every client a changed one.
	def, err := New()
	if err != nil || c.baseURLSet || c.apiBase != def.apiBase || c.sendBase != def.sendBase {
		opts |= undoc.OptBaseURL
	}
	if c.allowInsecureBaseURL {
		opts |= undoc.OptInsecureBaseURL
	}
	if err != nil || c.h == nil || c.h.Transport != def.h.Transport || transport.Replaced() ||
		c.h.Timeout != def.h.Timeout || c.h.Jar != def.h.Jar {
		opts |= undoc.OptHTTPClient
	}
	if def := retry.Default; c.retry.MaxAttempts != def.MaxAttempts || c.retry.BaseDelay != def.BaseDelay ||
		c.retry.MaxDelay != def.MaxDelay {
		opts |= undoc.OptRetry
	}
	if c.userAgent != useragent.Default() {
		opts |= undoc.OptUserAgent
	}

	return opts
}

// longIDPath is the path of [Client.ByLongID] after the base URL.
func longIDPath(longJarID string) string { return "/bank/jar/" + url.PathEscape(longJarID) }

const shortIDPath = "/api/handler"
