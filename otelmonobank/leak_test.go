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
			if string(kv.Key) == "http.target" && kv.Value.AsString() == target {
				return s
			}
		}
	}
	t.Fatalf("no span with http.target %q", target)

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
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended, "span must end when the client has a Timeout")
	assert.Equal(t, codes.Ok, spans[0].status.code)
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
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/x", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Ok, spans[0].status.code)
}

func TestWithTracer_transportErrorEndsSpan(t *testing.T) {
	tr := &recordingTracer{}
	boom := errors.New("boom")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { return nil, boom })),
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
	assert.True(t, b.ended, "span of the successful request must end")
	assert.Equal(t, codes.Ok, b.status.code)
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
		otelmonobank.WithTracer(tr),
	)
	req, _ := http.NewRequest(http.MethodGet, "/old", http.NoBody)
	require.NoError(t, c.Do(req, nil))

	spans := tr.recorded()
	require.Len(t, spans, 1)
	assert.True(t, spans[0].ended)
	assert.Equal(t, codes.Ok, spans[0].status.code)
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
func (g *gate) call(c monobank.Client, path string) <-chan error {
	done := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, path, http.NoBody)
		done <- c.Do(req, nil)
	}()
	<-g.started[path]

	return done
}

// Two of three requests in flight fail in transport. Neither error can
// be told apart from the other, so once the third request finishes,
// both failed spans end with a generic error and the successful one
// with Ok.
func TestWithTracer_twoConcurrentTransportErrors(t *testing.T) {
	tr := &recordingTracer{}
	g := newGate("/a", "/b", "/c")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		otelmonobank.WithTracer(tr),
	)
	a, b, cc := g.call(c, "/a"), g.call(c, "/b"), g.call(c, "/c")

	g.answer["/a"] <- errors.New("boom a")
	require.Error(t, <-a)
	g.answer["/b"] <- errors.New("boom b")
	require.Error(t, <-b)
	for _, s := range tr.recorded() {
		assert.False(t, s.ended, "nothing can be attributed while /c is in flight")
	}

	g.answer["/c"] <- nil
	require.NoError(t, <-cc)

	spans := tr.recorded()
	require.Len(t, spans, 3)
	for _, target := range []string{"/a", "/b"} {
		s := spanByTarget(t, spans, target)
		assert.True(t, s.ended, target)
		assert.Equal(t, codes.Error, s.status.code, target)
		assert.Equal(t, "transport error", s.status.desc, target)
		assert.NoError(t, s.err, "%s: an error that may be another request's is not recorded", target)
	}
	s := spanByTarget(t, spans, "/c")
	assert.True(t, s.ended)
	assert.Equal(t, codes.Ok, s.status.code)
}

// Two requests fail at once and nothing else is in flight: both spans
// end at once, without waiting for anything.
func TestWithTracer_allInFlightFail(t *testing.T) {
	tr := &recordingTracer{}
	g := newGate("/a", "/b")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		otelmonobank.WithTracer(tr),
	)
	a, b := g.call(c, "/a"), g.call(c, "/b")
	g.answer["/b"] <- errors.New("boom b")
	require.Error(t, <-b)
	g.answer["/a"] <- errors.New("boom a")
	require.Error(t, <-a)

	spans := tr.recorded()
	require.Len(t, spans, 2)
	for _, s := range spans {
		assert.True(t, s.ended)
		assert.Equal(t, codes.Error, s.status.code)
	}
}

// A request fails while another is in flight, and new requests keep
// starting. The error waits only for the requests that were in flight
// when it came; the span gets that error and ends at the time of it.
func TestWithTracer_failureWhileRequestsKeepArriving(t *testing.T) {
	tr := &recordingTracer{}
	g := newGate("/a", "/b", "/c", "/d")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		otelmonobank.WithTracer(tr),
	)
	a, b := g.call(c, "/a"), g.call(c, "/b")
	g.answer["/a"] <- errors.New("boom a")
	require.Error(t, <-a)

	cStart := time.Now()
	cc := g.call(c, "/c")
	g.answer["/b"] <- nil
	require.NoError(t, <-b)

	sa := spanByTarget(t, tr.recorded(), "/a")
	assert.True(t, sa.ended, "/a ends once /b, the other request in flight at the error, is over")
	require.Error(t, sa.err)
	assert.Contains(t, sa.err.Error(), "boom a")
	assert.False(t, sa.endAt.After(cStart), "the span ends at the time of the error")

	d := g.call(c, "/d")
	g.answer["/c"] <- nil
	require.NoError(t, <-cc)
	g.answer["/d"] <- nil
	require.NoError(t, <-d)

	spans := tr.recorded()
	require.Len(t, spans, 4)
	for _, target := range []string{"/b", "/c", "/d"} {
		s := spanByTarget(t, spans, target)
		assert.True(t, s.ended, target)
		assert.Equal(t, codes.Ok, s.status.code, target)
		assert.NoError(t, s.err, target)
	}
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
	assert.Equal(t, codes.Ok, spans[1].status.code)
}

// Two WithTracer options on one client: each tracer ends its own spans,
// also while requests run at once.
func TestWithTracer_twoTracersOnOneClient(t *testing.T) {
	tr1, tr2 := &recordingTracer{}, &recordingTracer{}
	g := newGate("/a", "/b")
	c := monobank.New(
		monobank.WithBaseURL("http://127.0.0.1"),
		monobank.WithHTTPDoer(g),
		otelmonobank.WithTracer(tr1),
		otelmonobank.WithTracer(tr2),
	)
	a, b := g.call(c, "/a"), g.call(c, "/b")
	g.answer["/a"] <- nil
	require.NoError(t, <-a)
	g.answer["/b"] <- nil
	require.NoError(t, <-b)

	for _, tr := range []*recordingTracer{tr1, tr2} {
		spans := tr.recorded()
		require.Len(t, spans, 2)
		for _, s := range spans {
			assert.True(t, s.ended)
			assert.Equal(t, codes.Ok, s.status.code)
		}
	}
}
