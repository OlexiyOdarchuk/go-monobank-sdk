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
