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
// span with http.method, http.url and http.target (identifiers in the
// path replaced by a route template, no query), http.status_code, and
// error attributes.
package otelmonobank

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// WithTracer returns a [monobank.Option] that instruments the client
// with OpenTelemetry tracing. Each HTTP request creates a span of the kind
// Client named "monobank HTTP <method>" with the attributes:
//
//   - http.method — request method
//   - http.url — scheme, host and route template of the request
//   - http.target — route template of the request path, for example
//     /personal/statement/{account}/{from}/{to}. Identifiers and
//     timestamps in the path are replaced by placeholders, and the
//     query is left out: spans often end up in a third-party APM.
//     A path the SDK does not know keeps only segments that are
//     plain words; the rest become {id}.
//   - http.status_code — response status (Int, per OTel semconv)
//   - error — on a transport failure, recorded with RecordError and
//     SetStatus. Its text shows any URL in it as scheme, host and
//     route template, without the query.
//
// The status of the span is Error for a transport failure and for a response
// with a status of 400 and above. Otherwise it is left unset, as the
// OpenTelemetry specification asks of a library: Ok is for the application to
// set. So a refusal that comes with a status of success (an errCode in a 200)
// leaves it unset too: it is in the body, which the hook cannot read. The call
// returns it as an error, to record in a span of your own.
//
// The span of an attempt is put in the request's context: the hook
// replaces the context of the *http.Request passed to [monobank.Client.Do]
// with one that has the span. After Do returns, req.Context() of the
// caller holds the span of the last attempt, already ended; a span
// started from that context is a child of it. Retries are traced per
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
			// A retry of the same request: its span is a sibling of the
			// previous attempt's, not a child.
			parent = prev.parent
		}
		ctx, span := tracer.Start(parent, "monobank HTTP "+r.Method,
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(
				attribute.String("http.method", r.Method),
				attribute.String("http.url", templateURL(r.URL)),
				attribute.String("http.target", routeTemplate(r.URL.Path)),
			),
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
		safe := redactError(err, a.url)
		span.RecordError(safe)
		span.SetStatus(codes.Error, safe.Error())

		return
	}
	span.SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
	if resp.StatusCode >= 400 {
		span.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
	}
}
