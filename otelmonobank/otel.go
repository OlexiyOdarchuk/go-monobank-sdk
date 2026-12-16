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
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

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
// Every span ends, also when the *http.Client has a Timeout (it sends
// a copy of the request) or the HTTPDoer answers with another request.
// The span travels in the request's context, so the response hook
// finds it from resp.Request. A transport error comes to the hook
// without a request: when only one request is in flight on the client
// it is that one's; otherwise the error waits until the other requests
// that were in flight at that moment finish, and then goes to the span
// that is left, ended at the time of the error. If several of them fail
// that way at once, their spans end with status Error and the text
// "transport error", because the errors cannot be told apart.
// Retries are traced per attempt: each attempt is a sibling span.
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

	t := &tracker{inflight: make(map[*attempt]struct{})}

	requestHook := func(r *http.Request) {
		parent := r.Context()
		if prev, ok := parent.Value(t).(*attempt); ok {
			// A retry of the same request: its span is a sibling of the
			// previous attempt's, not a child.
			parent = prev.parent
		}
		ctx, span := tracer.Start(parent, "monobank HTTP "+r.Method,
			trace.WithAttributes(
				attribute.String("http.method", r.Method),
				attribute.String("http.url", templateURL(r.URL)),
				attribute.String("http.target", routeTemplate(r.URL.Path)),
			),
		)
		a := &attempt{span: span, url: r.URL, parent: parent}
		t.add(a)
		// The hook may change the request in place, and the SDK sends
		// this same *http.Request; a copy made by the HTTP client keeps
		// the context, so the response hook can find the span.
		*r = *r.WithContext(context.WithValue(ctx, t, a))
	}

	responseHook := func(resp *http.Response, err error) {
		o := outcome{err: err, at: time.Now()}
		if resp != nil {
			o.status = resp.StatusCode
		}
		var own *attempt
		if resp != nil && resp.Request != nil {
			own, _ = resp.Request.Context().Value(t).(*attempt)
		}
		for _, f := range t.complete(own, o) {
			f.finish()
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

// attempt is one traced HTTP attempt. url is kept because on a
// transport error the response hook gets no request to read it from.
type attempt struct {
	span   trace.Span
	url    *url.URL
	parent context.Context
}

// outcome is what the response hook saw. status is 0 when there was no
// response.
type outcome struct {
	status int
	err    error
	at     time.Time
	// unknown: the attempt failed, but which of several errors is its
	// own cannot be told.
	unknown bool
}

// pending is an outcome that came without a request (a transport
// error): it belongs to one of cands, the attempts in flight when it
// came.
type pending struct {
	outcome
	cands map[*attempt]struct{}
}

// tracker matches outcomes to attempts of one client. It is shared by
// all goroutines that use the client. The tracker itself is the key of
// its attempts in request contexts, so two WithTracer options on one
// client keep apart.
type tracker struct {
	mu       sync.Mutex
	inflight map[*attempt]struct{}
	pending  []*pending
}

type finished struct {
	a *attempt
	o outcome
}

func (t *tracker) add(a *attempt) {
	t.mu.Lock()
	t.inflight[a] = struct{}{}
	t.mu.Unlock()
}

// complete records o for own, or, when own is not known, for one of the
// attempts in flight, and returns the attempts whose spans can end now.
// Spans are ended by the caller, outside the lock.
func (t *tracker) complete(own *attempt, o outcome) []finished {
	t.mu.Lock()
	defer t.mu.Unlock()

	var out []finished
	if _, ok := t.inflight[own]; ok {
		t.remove(own)
		out = append(out, finished{own, o})
	} else if len(t.inflight) > 0 {
		cands := make(map[*attempt]struct{}, len(t.inflight))
		for a := range t.inflight {
			cands[a] = struct{}{}
		}
		t.pending = append(t.pending, &pending{outcome: o, cands: cands})
	}

	return append(out, t.resolve()...)
}

// remove takes a, which has its outcome, out of the attempts in flight
// and out of every pending outcome's candidates.
func (t *tracker) remove(a *attempt) {
	delete(t.inflight, a)
	for _, p := range t.pending {
		delete(p.cands, a)
	}
}

// resolve gives each pending outcome to its attempt once that is the
// only candidate left.
func (t *tracker) resolve() []finished {
	var out []finished
	for changed := true; changed; {
		changed = false
		for i, p := range t.pending {
			if len(p.cands) > 1 {
				continue
			}
			t.pending = slices.Delete(t.pending, i, i+1)
			for a := range p.cands {
				t.remove(a)
				out = append(out, finished{a, p.outcome})
			}
			changed = true

			break
		}
	}
	// Each pending outcome belongs to a different attempt among the
	// candidates. When there are as many outcomes as candidates, all of
	// those attempts are over, though which outcome is whose is not
	// known.
	union := make(map[*attempt]struct{})
	var last time.Time
	for _, p := range t.pending {
		for a := range p.cands {
			union[a] = struct{}{}
		}
		if p.at.After(last) {
			last = p.at
		}
	}
	if len(t.pending) == 0 || len(t.pending) != len(union) {
		return out
	}
	t.pending = nil
	for a := range union {
		t.remove(a)
		out = append(out, finished{a, outcome{at: last, unknown: true}})
	}

	return out
}

func (f finished) finish() {
	span := f.a.span
	defer span.End(trace.WithTimestamp(f.o.at))

	switch {
	case f.o.unknown:
		span.SetStatus(codes.Error, "transport error")
	case f.o.err != nil:
		safe := redactError(f.o.err, f.a.url)
		span.RecordError(safe)
		span.SetStatus(codes.Error, safe.Error())
	case f.o.status != 0:
		span.SetAttributes(attribute.Int("http.status_code", f.o.status))
		if f.o.status >= 400 {
			span.SetStatus(codes.Error, http.StatusText(f.o.status))
		} else {
			span.SetStatus(codes.Ok, "")
		}
	}
}
