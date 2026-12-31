package monobank

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

// Only the standard transport is trusted to report its connections. With any
// other one a call that may not be repeated is not, a failure to connect
// included; a read and a call with a key are.
func TestCouldNotConnect_otherTransport(t *testing.T) {
	refused := connectFailures["refused"]
	for name, doer := range map[string]func(*http.Transport) HTTPDoer{
		"another transport": func(tr *http.Transport) HTTPDoer {
			return &http.Client{Transport: roundTripFunc(tr.RoundTrip)}
		},
		"another doer": func(tr *http.Transport) HTTPDoer {
			return doerFunc((&http.Client{Transport: tr}).Do)
		},
		"another protocol": func(tr *http.Transport) HTTPDoer {
			tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{"h2": nil}

			return &http.Client{Transport: tr}
		},
	} {
		for _, cc := range callClasses {
			t.Run(name+"/"+cc.name, func(t *testing.T) {
				d := &flakyDial{fail: 100, err: refused}
				c := cc.client(WithHTTPDoer(doer(&http.Transport{DialContext: d.dial})))
				require.ErrorIs(t, c.Do(cc.request(t, t.Context()), nil), refused)
				assert.EqualValues(t, cc.afterNetwork, d.calls.Load())
			})
		}
	}
}

// The standard transport stays the standard one after it was used or cloned,
// with HTTP/2 off, and when the client leaves the choice to net/http.
func TestCouldNotConnect_standardTransport(t *testing.T) {
	was := http.DefaultTransport
	defer func() { http.DefaultTransport = was }()
	cc := callClass{method: http.MethodPost, body: true, marked: true}
	try := func(want int, d *flakyDial, client *http.Client) {
		t.Helper()
		d.calls.Store(0)
		require.Error(t, cc.client(WithHTTPClient(client)).Do(cc.request(t, t.Context()), nil))
		assert.EqualValues(t, want, d.calls.Load())
	}
	d := &flakyDial{fail: 1 << 30, err: connectFailures["refused"]}
	tr := &http.Transport{DialContext: d.dial, ForceAttemptHTTP2: true}
	try(3, d, &http.Client{Transport: tr})
	try(3, d, &http.Client{Transport: tr})
	try(3, d, &http.Client{Transport: tr.Clone()})
	try(3, d, &http.Client{Transport: &http.Transport{
		DialContext: d.dial, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
	}})
	// A protocol of the caller's is seen after the transport was used too, and
	// one that replaces net/http's.
	type protocols = map[string]func(string, *tls.Conn) http.RoundTripper
	own := func(string, *tls.Conn) http.RoundTripper { return nil }
	for _, next := range []protocols{{"own": own}, {"h2": own}, {"h2": nil}} {
		used := &http.Transport{DialContext: d.dial, ForceAttemptHTTP2: true}
		client := &http.Client{Transport: used}
		try(3, d, client)
		used.TLSNextProto = next
		try(1, d, client)
	}
	// nil is the client that New builds.
	http.DefaultTransport = tr
	try(3, d, &http.Client{})
	try(3, d, nil)
	http.DefaultTransport = roundTripFunc(tr.RoundTrip)
	try(1, d, &http.Client{})
	try(1, d, nil)
}

// The transport of the moment is asked, also one put in after New.
func TestCouldNotConnect_optionAfterNew(t *testing.T) {
	d := &flakyDial{fail: 1 << 30, err: connectFailures["refused"]}
	tr := &http.Transport{DialContext: d.dial}
	cc := callClass{method: http.MethodPost, body: true, marked: true}
	for name, tc := range map[string]struct {
		first, then http.RoundTripper
		want        int
		notSent     bool
	}{
		"another one after the standard one": {tr, roundTripFunc(tr.RoundTrip), 1, false},
		"the standard one after another":     {roundTripFunc(tr.RoundTrip), tr, 3, true},
	} {
		t.Run(name, func(t *testing.T) {
			d.calls.Store(0)
			c := cc.client(WithBaseURL(localBase), WithRoundTripper(tc.first))
			WithRoundTripper(tc.then)(&c)
			err := c.Do(cc.request(t, t.Context()), nil)
			require.Error(t, err)
			assert.EqualValues(t, tc.want, d.calls.Load())
			assert.Equal(t, tc.notSent, NotSent(err))
		})
	}
}

// With another transport a write has one attempt.
func TestCouldNotConnect_anotherTransport(t *testing.T) {
	for _, cc := range callClasses {
		if cc.afterNetwork > 1 {
			continue
		}
		t.Run(cc.name, func(t *testing.T) {
			var served atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) }))
			defer srv.Close()
			connect := make(chan struct{})
			base := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				<-connect

				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}}
			defer base.CloseIdleConnections()
			var going sync.WaitGroup
			slow := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				asked := make(chan struct{})
				r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{GetConn: func(string) { close(asked) }}))
				going.Go(func() {
					if resp, err := base.RoundTrip(r); err == nil {
						_ = resp.Body.Close()
					}
				})
				<-asked

				return nil, errors.New("too slow")
			})
			c := cc.client(WithBaseURL(srv.URL), WithHTTPDoer(&http.Client{Transport: slow}))
			require.Error(t, c.Do(cc.request(t, t.Context()), nil))
			close(connect)
			going.Wait()
			assert.LessOrEqual(t, served.Load(), int32(1))
		})
	}
}

// The same with a transport of the caller that has two in it.
func TestCouldNotConnect_transportOfTheCaller(t *testing.T) {
	for _, cc := range callClasses {
		if cc.afterNetwork > 1 {
			continue
		}
		t.Run(cc.name, func(t *testing.T) {
			var served atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				served.Add(1)
				if conn, _, err := w.(http.Hijacker).Hijack(); assert.NoError(t, err) {
					_ = conn.Close()
				}
			}))
			defer srv.Close()
			first := &http.Transport{DialContext: (&flakyDial{fail: 100, err: connectFailures["refused"]}).dial}
			second := &http.Transport{DisableKeepAlives: true}
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				again := r.Clone(context.Background())
				again.Body = io.NopCloser(http.NoBody)
				again.ContentLength = 0
				again.GetBody = nil
				if _, err := first.RoundTrip(r); err == nil {
					return nil, errors.New("connected")
				}

				return second.RoundTrip(again)
			})
			require.Error(t, cc.client(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: rt})).
				Do(cc.request(t, t.Context()), nil))
			assert.EqualValues(t, 1, served.Load())
		})
	}
}

// What the SDK keeps in the context of a call does not reach a hook, which
// may use that context for a call of its own.
func TestRequestHook_contextHasNoMarksOfTheCall(t *testing.T) {
	d := &flakyDial{fail: 100, err: connectFailures["refused"]}
	other := New(WithRetry(3, time.Millisecond, time.Millisecond), WithHTTPClient(&http.Client{Transport: &http.Transport{DialContext: d.dial}}))
	var marked bool
	c := New(WithHTTPDoer(answerDoer(http.StatusOK)), WithRequestHook(func(r *http.Request) {
		marked = noretry.Is(r.Context())
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "/y", http.NoBody)
		if assert.NoError(t, err) {
			assert.Error(t, other.Do(req, nil))
		}
	}))
	ctx, call := notsent.Track(t.Context())
	require.NoError(t, c.Do(callClass{method: http.MethodPost, body: true, marked: true}.request(t, ctx), nil))
	assert.False(t, marked)
	assert.EqualValues(t, 3, d.calls.Load(), "the call of the hook keeps its own retries")
	assert.False(t, call.EarlierMayBeDone(), "the calls of the hook are not of this one")
}

// The same for a marked call that nobody tracks.
func TestRequestHook_contextHasNoMark(t *testing.T) {
	marked := true
	c := New(WithHTTPDoer(answerDoer(http.StatusOK)), WithRequestHook(func(r *http.Request) { marked = noretry.Is(r.Context()) }))
	require.NoError(t, c.Do(callClass{method: http.MethodPost, body: true, marked: true}.request(t, t.Context()), nil))
	assert.False(t, marked)
}

func answerDoer(status int) HTTPDoer {
	return doerFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	})
}

// A key that a request hook adds may be a new one each time, so it does not
// allow a repeat.
func TestRequestHook_keyDoesNotAllowRepeats(t *testing.T) {
	for name, answer := range map[string]HTTPDoer{
		"503":             answerDoer(http.StatusServiceUnavailable),
		"network failure": doerFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("reset") }),
	} {
		t.Run(name, func(t *testing.T) {
			var sent int
			c := New(WithRetry(3, time.Millisecond, time.Millisecond),
				WithRequestHook(func(r *http.Request) { r.Header.Set("Idempotency-Key", "k1") }),
				WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) { sent++; return answer.Do(r) })))
			require.Error(t, c.Do(callClass{method: http.MethodPost, body: true}.request(t, t.Context()), nil))
			assert.Equal(t, 1, sent)
		})
	}
}
