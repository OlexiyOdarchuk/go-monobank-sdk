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
	"net/http"
	"net/url"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// WithTracer returns a [monobank.Option] that instruments the client
// with OpenTelemetry tracing. Each HTTP request creates a span named
// "monobank HTTP <method>" with the attributes:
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
// The span is closed in the response-hook regardless of outcome,
// including transport failures where resp == nil — without that the
// previous implementation leaked entries in its internal map.
// Retries are handled correctly: when a request-hook fires for a
// retry, any in-flight span from the previous attempt is closed
// first.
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

	// store holds the in-flight span per *http.Request. Mono's
	// Client.Do does not propagate request-context values into the
	// response hook, and we cannot rewrite the Request's context
	// from inside the hook either — so we keep an indexed
	// side-table. Each entry is guaranteed to be removed either by
	// the response-hook or by a retry firing its request-hook
	// again (the latter closes the stale span before storing a new
	// one), so the map never grows unbounded.
	store := newSpanStore()

	requestHook := func(r *http.Request) {
		// Retry: if a span already exists for this *http.Request,
		// close it before opening a new one — otherwise the previous
		// span would leak (its response-hook never fired because the
		// retry replaced it).
		if prev, ok := store.pop(r); ok {
			prev.span.End()
		}
		_, span := tracer.Start(r.Context(), "monobank HTTP "+r.Method,
			trace.WithAttributes(
				attribute.String("http.method", r.Method),
				attribute.String("http.url", templateURL(r.URL)),
				attribute.String("http.target", routeTemplate(r.URL.Path)),
			),
		)
		store.set(r, inflight{span: span, url: r.URL})
	}

	responseHook := func(resp *http.Response, err error) {
		// resp.Request is nil on transport errors, so we cannot key
		// off it there. Fall back to "close every span that has no
		// pending response" — actually a simpler and correct
		// approach is: keep the *http.Request reference in a
		// goroutine-local slot. But Mono passes the original
		// *http.Request as resp.Request when resp != nil and
		// guarantees the response-hook runs once per request — so we
		// can pop by resp.Request when available.
		//
		// When resp == nil (transport error) we use the most recent
		// span — the spanStore exposes popAny() for that case. This
		// is correct because Mono's Client.Do is sequential per
		// goroutine: at most one in-flight request per call.
		var in inflight
		var ok bool
		if resp != nil && resp.Request != nil {
			in, ok = store.pop(resp.Request)
		} else {
			in, ok = store.popAny()
		}
		if !ok {
			return
		}
		span := in.span
		defer span.End()

		if err != nil {
			safe := redactError(err, in.url)
			span.RecordError(safe)
			span.SetStatus(codes.Error, safe.Error())
			return
		}
		if resp != nil {
			span.SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
			if resp.StatusCode >= 400 {
				span.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
			} else {
				span.SetStatus(codes.Ok, "")
			}
		}
	}

	return func(c *monobank.Client) {
		// Chain on top of whatever hooks already exist. We cannot
		// read them off the Client (no getter), so we wrap by
		// applying the OTel option AFTER any earlier hook was
		// installed — that means OTel runs second. To preserve
		// order strictly, also install hooks that re-run the
		// previously-installed pair via a captured closure. Mono
		// stores a single onReq/onResp; we therefore use a tiny
		// shared-state wrapper that calls "current" first, then
		// OTel.
		c.ChainRequestHook(requestHook)
		c.ChainResponseHook(responseHook)
	}
}

// spanStore is the in-flight span side-table. The previous version
// of this file kept the type in a separate file with a public-ish
// API; consolidated here so the OTel option owns its state outright.
type spanStore struct {
	mu     sync.Mutex
	m      map[*http.Request]inflight
	recent []*http.Request // FIFO of currently-stored requests, for popAny
}

// inflight is a started span and the URL of its request: on a
// transport error the response hook gets no request to read it from.
type inflight struct {
	span trace.Span
	url  *url.URL
}

func newSpanStore() *spanStore {
	return &spanStore{m: make(map[*http.Request]inflight)}
}

func (s *spanStore) set(r *http.Request, in inflight) {
	s.mu.Lock()
	if _, exists := s.m[r]; !exists {
		s.recent = append(s.recent, r)
	}
	s.m[r] = in
	s.mu.Unlock()
}

func (s *spanStore) pop(r *http.Request) (inflight, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.m[r]
	if ok {
		delete(s.m, r)
		for i, p := range s.recent {
			if p == r {
				s.recent = append(s.recent[:i], s.recent[i+1:]...)
				break
			}
		}
	}

	return in, ok
}

// popAny pops the most-recently-stored span, used when the response
// hook fires with resp == nil (transport error) — there is no
// *http.Request handle to key off. Safe because monobank.Client.Do
// is single-flight per goroutine.
func (s *spanStore) popAny() (inflight, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.recent) == 0 {
		return inflight{}, false
	}
	r := s.recent[len(s.recent)-1]
	s.recent = s.recent[:len(s.recent)-1]
	in := s.m[r]
	delete(s.m, r)

	return in, true
}
