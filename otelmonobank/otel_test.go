package otelmonobank_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/embedded"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// --- recording tracer (мінімальна імплементація trace.Tracer для тестів) ---

type recordedSpan struct {
	name   string
	kind   trace.SpanKind
	attrs  []attribute.KeyValue
	err    error
	status struct {
		code codes.Code
		desc string
	}
	ended bool
	endAt time.Time
	// parent is the span in the context passed to Start, if it is one
	// of this tracer's.
	parent *recordedSpan
}

type recordingTracer struct {
	embedded.Tracer
	mu    sync.Mutex
	spans []*recordedSpan
}

func (t *recordingTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	s := &recordedSpan{name: name}
	// Витягнути attributes, передані як WithAttributes(...) у Start.
	cfg := trace.NewSpanStartConfig(opts...)
	s.attrs = append(s.attrs, cfg.Attributes()...)
	s.kind = cfg.SpanKind()
	if p, ok := trace.SpanFromContext(ctx).(*recordingSpan); ok {
		s.parent = p.rec
	}
	t.mu.Lock()
	t.spans = append(t.spans, s)
	t.mu.Unlock()
	span := &recordingSpan{tr: t, rec: s}

	return trace.ContextWithSpan(ctx, span), span
}

func (t *recordingTracer) recorded() []*recordedSpan {
	t.mu.Lock()
	defer t.mu.Unlock()
	cp := make([]*recordedSpan, len(t.spans))
	copy(cp, t.spans)
	return cp
}

type recordingSpan struct {
	embedded.Span
	tr  *recordingTracer
	rec *recordedSpan
}

func (s *recordingSpan) End(opts ...trace.SpanEndOption) {
	s.rec.ended = true
	cfg := trace.NewSpanEndConfig(opts...)
	s.rec.endAt = cfg.Timestamp()
}
func (s *recordingSpan) AddEvent(string, ...trace.EventOption) {}
func (s *recordingSpan) AddLink(trace.Link)                    {}
func (s *recordingSpan) IsRecording() bool                     { return true }
func (s *recordingSpan) RecordError(err error, _ ...trace.EventOption) {
	s.rec.err = err
}
func (s *recordingSpan) SpanContext() trace.SpanContext { return trace.SpanContext{} }
func (s *recordingSpan) SetStatus(code codes.Code, desc string) {
	s.rec.status.code = code
	s.rec.status.desc = desc
}
func (s *recordingSpan) SetName(string) {}
func (s *recordingSpan) SetAttributes(kv ...attribute.KeyValue) {
	s.rec.attrs = append(s.rec.attrs, kv...)
}
func (s *recordingSpan) TracerProvider() trace.TracerProvider { return nil }

// --- тести ---

func TestWithTracer_recordsRequestAndResponse(t *testing.T) {
	tr := &recordingTracer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := monobank.New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.Contains(t, spans[0].name, "monobank HTTP GET")
	assert.True(t, spans[0].ended, "span має бути закритий через End()")
	assert.Equal(t, codes.Unset, spans[0].status.code, "success is for the application to state")
	assert.Equal(t, trace.SpanKindClient, spans[0].kind)

	// Атрибути.
	attrs := map[string]attribute.Value{}
	for _, kv := range spans[0].attrs {
		attrs[string(kv.Key)] = kv.Value
	}
	assert.Equal(t, "GET", attrs["http.method"].AsString())
	// http.url is now redacted (path-only) — must contain the
	// server's host but never the query (none in this test).
	assert.Contains(t, attrs["http.url"].AsString(), srv.URL)
	// http.status_code is now Int (per OTel semconv), not String.
	assert.Equal(t, int64(200), attrs["http.status_code"].AsInt64())
}

func TestWithTracer_recordsTransportError(t *testing.T) {
	tr := &recordingTracer{}
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1:1"),
		monobank.WithHTTPClient(&http.Client{}),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.Error(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Error, spans[0].status.code)
}

func TestWithTracer_recordsHTTPError(t *testing.T) {
	tr := &recordingTracer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	c := monobank.New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	_ = c.Do(req, nil) // 400 → APIError, але span закриється у response-hook

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Error, spans[0].status.code, "4xx → status Error")
}

// A refusal in a 200 is in the body, which the hook may not read: its span is
// left as that of any 200. The call returns the error.
func TestWithTracer_refusalInA200(t *testing.T) {
	tr := &recordingTracer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errCode":"X","errText":"y"}`))
	}))
	defer srv.Close()

	c := monobank.New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()), otelmonobank.WithTracer(tr))
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	var refused *monobank.APIError
	require.ErrorAs(t, c.Do(req, nil), &refused)

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Unset, spans[0].status.code)
	assert.Empty(t, spans[0].status.desc)
}

func TestWithTracer_perRetry(t *testing.T) {
	tr := &recordingTracer{}
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		if hits == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := monobank.New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(3, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	assert.Equal(t, 2, len(spans), "по одному span на спробу (1 ретрай)")
}

func TestWithTracer_nilTracer_noop(t *testing.T) {
	// nil tracer → опція має бути no-op (не панічити).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := monobank.New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		otelmonobank.WithTracer(nil),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))
}

func TestWithTracer_noopProvider(t *testing.T) {
	// Перевірка, що з реальним OTel noop-провайдером воно не падає.
	tracer := noop.NewTracerProvider().Tracer("test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := monobank.New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		otelmonobank.WithTracer(tracer),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))
}
