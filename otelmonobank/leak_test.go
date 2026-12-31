package otelmonobank_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func okResponse(r *http.Request) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{}`)),
		Request:    r,
	}
}

func spanByTarget(t *testing.T, spans []*recordedSpan, target string) *recordedSpan {
	t.Helper()
	for _, s := range spans {
		for _, kv := range s.attrs {
			if string(kv.Key) == "url.template" && kv.Value.AsString() == target {
				return s
			}
		}
	}
	t.Fatalf("no span with url.template %q", target)

	return nil
}

// An *http.Client with a Timeout sends a copy of the request, so
// resp.Request is not the request the hooks saw. The span must still
// end.
func TestWithTracer_clientTimeoutEndsSpan(t *testing.T) {
	tr := &recordingTracer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	hc := srv.Client()
	hc.Timeout = time.Minute
	c := monobank.New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(hc),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended, "span must end when the client has a Timeout")
	assert.Equal(t, codes.Unset, spans[0].status.code)
}

// A doer that answers with a request other than the one it was given
// (a middleware that clones the request, or one that follows a
// redirect) must not leave the span open.
func TestWithTracer_doerReturnsOtherRequestEndsSpan(t *testing.T) {
	tr := &recordingTracer{}
	doer := doerFunc(func(r *http.Request) (*http.Response, error) {
		return okResponse(r.Clone(r.Context())), nil
	})
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(doer),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Unset, spans[0].status.code)
}

func TestWithTracer_transportErrorEndsSpan(t *testing.T) {
	tr := &recordingTracer{}
	boom := errors.New("boom")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { return nil, boom })),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.Error(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Error, spans[0].status.code)
	require.Error(t, spans[0].err)
}

// Two requests are in flight on one client; the one that started first
// fails in transport. The error belongs to its span, and both spans
// end. Channels fix the order: A starts, B starts, A fails, B
// succeeds.
func TestWithTracer_concurrentTransportErrorStaysWithItsSpan(t *testing.T) {
	tr := &recordingTracer{}
	aStarted := make(chan struct{})
	bStarted := make(chan struct{})
	aDone := make(chan struct{})
	boom := errors.New("boom")

	doer := doerFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/a":
			close(aStarted)
			<-bStarted

			return nil, boom
		case "/b":
			close(bStarted)
			<-aDone

			return okResponse(r), nil
		}

		return nil, errors.New("unexpected path " + r.URL.Path)
	})
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(doer),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)

	var wg sync.WaitGroup
	var errA, errB error
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer close(aDone)
		req, _ := http.NewRequest(http.MethodGet, "/a", http.NoBody)
		errA = c.Do(req, nil)
	}()
	go func() {
		defer wg.Done()
		<-aStarted
		req, _ := http.NewRequest(http.MethodGet, "/b", http.NoBody)
		errB = c.Do(req, nil)
	}()
	wg.Wait()
	require.Error(t, errA)
	require.NoError(t, errB)

	spans := tr.recorded()
	require.Len(t, spans, 2)
	a := spanByTarget(t, spans, "/a")
	b := spanByTarget(t, spans, "/b")
	assert.True(t, a.ended, "span of the failed request must end")
	assert.Equal(t, codes.Error, a.status.code)
	require.Error(t, a.err)
	assert.Equal(t, "boom", a.err.Error())
	assert.True(t, b.ended, "span of the successful request must end")
	assert.Equal(t, codes.Unset, b.status.code)
	assert.NoError(t, b.err, "the error of /a must not land on the span of /b")
}

// A doer that follows a redirect answers with the request of the last
// hop. The SDK's own *http.Client never follows one, but an HTTPDoer
// may.
func TestWithTracer_followedRedirectEndsSpan(t *testing.T) {
	tr := &recordingTracer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusFound)

			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	follow := srv.Client()
	c := monobank.New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPDoer(doerFunc(follow.Do)),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/old", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Unset, spans[0].status.code)
}

// gate makes a fake doer answer each path when the test says so.
type gate struct {
	mu      sync.Mutex
	started map[string]chan struct{}
	answer  map[string]chan error // nil error: 200
}

func newGate(paths ...string) *gate {
	g := &gate{started: map[string]chan struct{}{}, answer: map[string]chan error{}}
	for _, p := range paths {
		g.started[p] = make(chan struct{})
		g.answer[p] = make(chan error, 1)
	}

	return g
}

func (g *gate) Do(r *http.Request) (*http.Response, error) {
	g.mu.Lock()
	started, answer := g.started[r.URL.Path], g.answer[r.URL.Path]
	g.mu.Unlock()
	close(started)
	if err := <-answer; err != nil {
		return nil, err
	}

	return okResponse(r), nil
}

// call starts c.Do for path once the doer has received it, and returns
// a channel that gets the result of c.Do.
func (g *gate) call(c *monobank.Client, path string) <-chan error {
	done := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, path, http.NoBody)
		done <- c.Do(req, nil)
	}()
	<-g.started[path]

	return done
}

// assertFailed checks that the span of target has ended with exactly
// the error want.
func assertFailed(t *testing.T, tr *recordingTracer, target, want string) {
	t.Helper()
	s := spanByTarget(t, tr.recorded(), target)
	assert.True(t, s.ended, "%s: span must end when its request fails", target)
	assert.Equal(t, codes.Error, s.status.code, target)
	if assert.Error(t, s.err, target) {
		assert.Equal(t, want, s.err.Error(), target)
	}
}

func assertOK(t *testing.T, tr *recordingTracer, target string) {
	t.Helper()
	s := spanByTarget(t, tr.recorded(), target)
	assert.True(t, s.ended, target)
	assert.Equal(t, codes.Unset, s.status.code, target)
	assert.NoError(t, s.err, target)
}

// Several requests fail in transport while others are in flight. Each
// span ends as soon as its request fails, with its own error.
func TestWithTracer_concurrentFailuresEndAtOnce(t *testing.T) {
	tr := &recordingTracer{}
	g := newGate("/a", "/b", "/c")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	a, b, cc := g.call(&c, "/a"), g.call(&c, "/b"), g.call(&c, "/c")

	g.answer["/b"] <- errors.New("boom b")
	require.Error(t, <-b)
	assertFailed(t, tr, "/b", "boom b")

	g.answer["/a"] <- errors.New("boom a")
	require.Error(t, <-a)
	assertFailed(t, tr, "/a", "boom a")
	assert.False(t, spanByTarget(t, tr.recorded(), "/c").ended)

	g.answer["/c"] <- nil
	require.NoError(t, <-cc)
	assertOK(t, tr, "/c")
}

// Requests keep starting and failing while one stays in flight; each
// failure ends its own span at once.
func TestWithTracer_failuresWhileRequestsKeepArriving(t *testing.T) {
	tr := &recordingTracer{}
	g := newGate("/a", "/b", "/c", "/d")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	a, b := g.call(&c, "/a"), g.call(&c, "/b")
	g.answer["/a"] <- errors.New("boom a")
	require.Error(t, <-a)
	assertFailed(t, tr, "/a", "boom a")

	cc, d := g.call(&c, "/c"), g.call(&c, "/d")
	g.answer["/d"] <- errors.New("boom d")
	require.Error(t, <-d)
	assertFailed(t, tr, "/d", "boom d")

	g.answer["/c"] <- nil
	require.NoError(t, <-cc)
	assertOK(t, tr, "/c")
	g.answer["/b"] <- errors.New("boom b")
	require.Error(t, <-b)
	assertFailed(t, tr, "/b", "boom b")
}

// A request whose response hook never runs (the doer panicked and the
// caller recovered) leaves only its own span open; later failures end
// theirs.
func TestWithTracer_recoveredPanicThenFailures(t *testing.T) {
	tr := &recordingTracer{}
	g := newGate("/a", "/b")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/p" {
				panic("doer")
			}

			return g.Do(r)
		})),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	func() {
		defer func() { assert.NotNil(t, recover()) }()
		req, _ := http.NewRequest(http.MethodGet, "/p", http.NoBody)
		_ = c.Do(req, nil)
	}()

	a, b := g.call(&c, "/a"), g.call(&c, "/b")
	g.answer["/a"] <- errors.New("boom a")
	require.Error(t, <-a)
	assertFailed(t, tr, "/a", "boom a")
	g.answer["/b"] <- errors.New("boom b")
	require.Error(t, <-b)
	assertFailed(t, tr, "/b", "boom b")

	assert.False(t, spanByTarget(t, tr.recorded(), "/p").ended)
}

// A hung request does not hold up the spans of requests that fail or
// succeed next to it.
func TestWithTracer_hungRequestNextToFailures(t *testing.T) {
	tr := &recordingTracer{}
	g := newGate("/h", "/a", "/b")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	h := g.call(&c, "/h")
	t.Cleanup(func() {
		g.answer["/h"] <- nil
		<-h
	})

	a, b := g.call(&c, "/a"), g.call(&c, "/b")
	g.answer["/a"] <- errors.New("boom a")
	require.Error(t, <-a)
	assertFailed(t, tr, "/a", "boom a")
	g.answer["/b"] <- nil
	require.NoError(t, <-b)
	assertOK(t, tr, "/b")

	assert.False(t, spanByTarget(t, tr.recorded(), "/h").ended)
}

// The transport sees the attempt's span in the request context, so its
// own spans nest under it; a retry's span is a sibling of the first
// attempt's, not its child.
func TestWithTracer_spanInRequestContext(t *testing.T) {
	tr := &recordingTracer{}
	var seen []trace.Span
	n := 0
	doer := doerFunc(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, trace.SpanFromContext(r.Context()))
		n++
		resp := okResponse(r)
		if n == 1 {
			resp.StatusCode = http.StatusServiceUnavailable
		}

		return resp, nil
	})
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(doer),
		monobank.WithRetry(2, 0, 0),
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 2)
	require.Len(t, seen, 2)
	for i := range spans {
		assert.True(t, spans[i].ended)
		assert.Nil(t, spans[i].parent, "attempt %d is not a child of an earlier attempt", i)
		rs, ok := seen[i].(*recordingSpan)
		require.True(t, ok, "attempt %d: no span in the request context", i)
		assert.Same(t, spans[i], rs.rec)
	}
	assert.Equal(t, codes.Error, spans[0].status.code)
	assert.Equal(t, codes.Unset, spans[1].status.code)
}

// Two WithTracer options on one client: each tracer ends its own spans,
// also while requests run at once.
func TestWithTracer_twoTracersOnOneClient(t *testing.T) {
	tr1, tr2 := &recordingTracer{}, &recordingTracer{}
	g := newGate("/a", "/b")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		monobank.WithRetry(1, 0, 0),
		otelmonobank.WithTracer(tr1),
		otelmonobank.WithTracer(tr2),
	)
	a, b := g.call(&c, "/a"), g.call(&c, "/b")
	g.answer["/a"] <- nil
	require.NoError(t, <-a)
	g.answer["/b"] <- nil
	require.NoError(t, <-b)

	for _, tr := range []*recordingTracer{tr1, tr2} {
		spans := tr.recorded()
		require.Len(t, spans, 2)
		for _, s := range spans {
			assert.True(t, s.ended)
			assert.Equal(t, codes.Unset, s.status.code)
		}
	}
}
