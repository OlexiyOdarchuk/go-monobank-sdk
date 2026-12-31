// Package otelmonobank is the OpenTelemetry integration for
// go-monobank-sdk.
//
// It lives in a separate sub-module so that callers who do not use
// OpenTelemetry are not forced to depend on
// `go.opentelemetry.io/otel`. Import it explicitly when you need
// tracing:
//
//	import (
//	    "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
//	    "github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
//	    "go.opentelemetry.io/otel"
//	)
//
//	cli := personal.New(token, otelmonobank.WithTracer(otel.Tracer("my-app")))
//
// Each HTTP request — every retry attempt included — becomes its own
// span with the attributes of the OpenTelemetry semantic conventions for
// HTTP client spans. Identifiers in the path are replaced and the query is
// left out; see [WithTracer].
package otelmonobank

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// WithTracer returns a [monobank.Option] that instruments the client
// with OpenTelemetry tracing. Each HTTP request creates a span of the kind
// Client named "<method> <route template>", for example
// "GET /personal/statement/{account}/{from}/{to}". The names are those of the
// [semantic conventions for HTTP client spans]; all but url.template are
// stable there:
//
//   - http.request.method — request method. One that the convention does not
//     list is _OTHER, with the method itself in http.request.method_original
//     and HTTP in the name of the span.
//   - server.address, server.port — host and port of the request; the port is
//     the default one of the scheme if the base URL has none.
//   - url.template — route template of the request path. Identifiers and
//     timestamps in the path are replaced by placeholders, and the
//     query is left out: spans often end up in a third-party APM.
//     A path the SDK does not know keeps only segments that are
//     plain words; the rest become {id}. The convention has the attribute in
//     development: its name may still change.
//   - url.full — the URL without what the template leaves out, for example
//     https://api.monobank.ua/personal/statement/REDACTED/REDACTED/REDACTED.
//     The convention requires the attribute and lets sensitive content be
//     removed. The query is not in it, not even the names of its keys.
//   - http.request.resend_count — number of the repeat, from 1; the first
//     attempt has none. It needs a root module version that tells it to the
//     request hook.
//   - http.response.status_code — response status (Int)
//   - error.type — for a span with the status Error. After an answer it is the
//     status code as a string. Without one it is timeout, dns_error, tls_error
//     (a certificate that is not trusted, or an alert), connection_error, or
//     _OTHER for everything else.
//
// A request without an answer is also recorded with RecordError, and the text
// is the description of the status. It shows any URL as scheme, host and
// route template, without the query.
//
// The status of the span is Error for a transport failure and for a response
// with a status of 400 and above, then without a description. Otherwise it is
// left unset, as the OpenTelemetry specification asks of a library: Ok is for
// the application to set. So a refusal that comes with a status of success (an
// errCode in a 200) leaves it unset too: it is in the body, which the hook
// cannot read. The call returns it as an error, to record in a span of your own.
//
// A request that the caller cancelled through its context is not an error in
// the convention: its span has neither a status nor an error. A deadline that
// passed is a timeout.
//
// The span of an attempt is put in the context of the request of that
// attempt, so the spans of a transport are its children. The request passed
// to [monobank.Client.Do] is not changed (up to v2.3 of the root module its
// context held the span of the last attempt). Retries are traced per
// attempt, each as a sibling span.
//
// The response hook finds the span through resp.Request, so it also ends
// when the *http.Client has a Timeout (it sends a copy of the request)
// or the HTTPDoer answers with another request. On a transport failure
// it finds the request through the error, which needs a root module
// version whose response hooks get it (see [monobank.WithResponseHook]);
// with an older one, spans of transport failures do not end. An attempt
// whose response hook never runs (a panic in the HTTPDoer) leaves only
// its own span open.
//
// If tracer == nil the option is a no-op.
//
// Hook composition: WithTracer CHAINS its hooks on top of any
// existing [monobank.WithRequestHook] / [monobank.WithResponseHook]
// — previous hooks fire first, then the OTel one. Put WithTracer
// AFTER any application hooks you want to run first.
//
// [semantic conventions for HTTP client spans]: https://opentelemetry.io/docs/specs/semconv/http/http-spans/#http-client-span
func WithTracer(tracer trace.Tracer) monobank.Option {
	if tracer == nil {
		return func(*monobank.Client) {}
	}

	// Each WithTracer has its own key, so two of them on one client
	// keep their spans apart.
	key := &ctxKey{}

	requestHook := func(r *http.Request) {
		parent := r.Context()
		if prev, ok := parent.Value(key).(*attempt); ok {
			// A retry on the same request, as root modules up to v2.3 make it:
			// its span is a sibling of the previous attempt's, not a child.
			parent = prev.parent
		}
		name, attrs := requestAttributes(r, routeTemplate(r.URL.Path))
		ctx, span := tracer.Start(parent, name,
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(attrs...),
		)
		a := &attempt{span: span, url: r.URL, parent: parent}
		// The hook may change the request in place, and the SDK sends
		// this same *http.Request; a copy made by the HTTP client keeps
		// the context.
		*r = *r.WithContext(context.WithValue(ctx, key, a))
	}

	responseHook := func(resp *http.Response, err error) {
		var req *http.Request
		if resp != nil {
			req = resp.Request
		} else {
			var failed interface{ Request() *http.Request }
			if errors.As(err, &failed) {
				req = failed.Request()
			}
		}
		if req == nil {
			return
		}
		a, ok := req.Context().Value(key).(*attempt)
		if !ok {
			return
		}
		a.finish(resp, err)
	}

	return func(c *monobank.Client) {
		c.ChainRequestHook(requestHook)
		c.ChainResponseHook(responseHook)
	}
}

// ctxKey is not empty: pointers to distinct zero-size values may be
// equal.
type ctxKey struct{ _ byte }

// attempt is one traced HTTP attempt. url is kept for redacting the
// error text; parent is the context the span was started from.
type attempt struct {
	span   trace.Span
	url    *url.URL
	parent context.Context
}

func (a *attempt) finish(resp *http.Response, err error) {
	span := a.span
	defer span.End()

	if err != nil {
		if cancelled(a.parent, err) {
			return
		}
		span.SetAttributes(errorType(err))
		safe := redactError(err, a.url)
		span.RecordError(safe)
		span.SetStatus(codes.Error, safe.Error())

		return
	}
	span.SetAttributes(semconv.HTTPResponseStatusCode(resp.StatusCode))
	if resp.StatusCode >= 400 {
		span.SetAttributes(semconv.ErrorTypeKey.String(strconv.Itoa(resp.StatusCode)))
		// No description: the status code says the reason.
		span.SetStatus(codes.Error, "")
	}
}
