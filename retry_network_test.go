package monobank

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
)

// callClass is a kind of call by what decides its repeats. afterNetwork is
// how many of 3 attempts a network failure takes once something may have
// been sent.
type callClass struct {
	name         string
	method       string
	key, body    bool
	read, marked bool
	unsafe       bool
	otherKey     bool // X-Idempotency-Key, which promises nothing
	afterNetwork int
}

var callClasses = []callClass{
	{name: "GET", method: http.MethodGet, afterNetwork: 3},
	{name: "HEAD", method: http.MethodHead, afterNetwork: 3},
	{name: "OPTIONS", method: http.MethodOptions, afterNetwork: 3},
	{name: "read-only POST", method: http.MethodPost, body: true, read: true, afterNetwork: 3},
	{name: "keyed POST", method: http.MethodPost, body: true, key: true, afterNetwork: 3},
	{name: "keyed POST without a body", method: http.MethodPost, key: true, afterNetwork: 3},
	{name: "keyed PATCH", method: http.MethodPatch, body: true, key: true, afterNetwork: 3},
	{name: "POST", method: http.MethodPost, body: true, afterNetwork: 1},
	{name: "POST with X-Idempotency-Key", method: http.MethodPost, body: true, otherKey: true, afterNetwork: 1},
	{name: "POST without a body", method: http.MethodPost, afterNetwork: 1},
	{name: "PATCH", method: http.MethodPatch, body: true, afterNetwork: 1},
	{name: "PUT", method: http.MethodPut, body: true, afterNetwork: 1},
	{name: "DELETE", method: http.MethodDelete, afterNetwork: 1},
	{name: "POST with WithUnsafeRetries", method: http.MethodPost, body: true, unsafe: true, afterNetwork: 1},
	{name: "POST with WithUnsafeRetries and X-Idempotency-Key", method: http.MethodPost, body: true, unsafe: true, otherKey: true, afterNetwork: 1},
	{name: "GET sent once", method: http.MethodGet, marked: true, afterNetwork: 1},
	{name: "POST sent once", method: http.MethodPost, body: true, marked: true, afterNetwork: 1},
	{name: "keyed POST sent once", method: http.MethodPost, body: true, key: true, marked: true, afterNetwork: 1},
	{name: "POST sent once with WithUnsafeRetries", method: http.MethodPost, body: true, unsafe: true, marked: true, afterNetwork: 1},
}

func (cc callClass) wantBody() string {
	if cc.body {
		return `{"a":1}`
	}

	return ""
}

func (cc callClass) request(t *testing.T, ctx context.Context) *http.Request { //nolint:revive // t first
	t.Helper()
	if cc.marked {
		ctx = noretry.With(ctx)
	}
	var body io.Reader = http.NoBody
	if cc.body {
		body = strings.NewReader(cc.wantBody())
	}
	req, err := http.NewRequestWithContext(ctx, cc.method, "/x", body)
	require.NoError(t, err)
	if cc.key {
		req.Header.Set("Idempotency-Key", "k1")
	}
	if cc.otherKey {
		req.Header.Set("X-Idempotency-Key", "k1")
	}
	if cc.read {
		readpost.Mark(req)
	}

	return req
}

// client is one whose pauses are short.
func (cc callClass) client(opts ...Option) Client {
	return New(append([]Option{WithRetry(3, time.Millisecond, time.Millisecond), WithUnsafeRetries(cc.unsafe)}, opts...)...)
}

// After a failure that may have come after the request was sent, only a read
// and a call with a key are repeated.
func TestNetworkFailure_repeatedPerClass(t *testing.T) {
	reset := errors.New("connection reset")
	for _, cc := range callClasses {
		t.Run(cc.name, func(t *testing.T) {
			var bodies []string
			c := cc.client(WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				b, err := io.ReadAll(bodyOf(r))
				require.NoError(t, err)
				bodies = append(bodies, string(b))

				return nil, reset
			})))

			err := c.Do(cc.request(t, t.Context()), nil)

			require.ErrorIs(t, err, reset)
			assert.Equal(t, cc.write(), strings.Contains(err.Error(), mayBeDoneNote), err.Error())
			require.Len(t, bodies, cc.afterNetwork)
			for _, b := range bodies {
				assert.Equal(t, cc.wantBody(), b)
			}
		})
	}
}

func bodyOf(r *http.Request) io.Reader {
	if r.Body == nil {
		return http.NoBody
	}

	return r.Body
}

// The same over a real connection that the server closes without an answer.
func TestNetworkFailure_droppedConnection(t *testing.T) {
	for _, cc := range callClasses {
		t.Run(cc.name, func(t *testing.T) {
			var seen atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				seen.Add(1)
				conn, _, err := w.(http.Hijacker).Hijack()
				if assert.NoError(t, err) {
					_ = conn.Close()
				}
			}))
			defer srv.Close()
			c := cc.client(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

			require.Error(t, c.Do(cc.request(t, t.Context()), nil))
			assert.EqualValues(t, cc.afterNetwork, seen.Load())
		})
	}
}

// flakyDial fails the first fail dials with err and counts them all.
type flakyDial struct {
	fail  int32
	err   error
	calls atomic.Int32
}

func (d *flakyDial) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if d.calls.Add(1) <= d.fail {
		return nil, d.err
	}

	return (&net.Dialer{}).DialContext(ctx, network, addr)
}

var connectFailures = map[string]error{
	"refused":       &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")},
	"failed lookup": &net.DNSError{Err: "no such host", Name: "bank.example", IsNotFound: true},
}

// A request that could not connect was not sent, so every call is repeated,
// one that is sent once included, and the server sees it once.
func TestNetworkFailure_couldNotConnect(t *testing.T) {
	for failure, dialErr := range connectFailures {
		for _, cc := range callClasses {
			t.Run(failure+"/"+cc.name, func(t *testing.T) {
				var mu sync.Mutex
				var bodies []string
				srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					b, _ := io.ReadAll(r.Body)
					mu.Lock()
					defer mu.Unlock()
					bodies = append(bodies, string(b))
				}))
				defer srv.Close()
				d := &flakyDial{fail: 2, err: dialErr}
				tr := &http.Transport{DialContext: d.dial}
				defer tr.CloseIdleConnections()
				c := cc.client(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: tr}))

				require.NoError(t, c.Do(cc.request(t, t.Context()), nil))
				mu.Lock()
				defer mu.Unlock()
				assert.Equal(t, []string{cc.wantBody()}, bodies)
				assert.EqualValues(t, 3, d.calls.Load())
			})
			t.Run(failure+" every time/"+cc.name, func(t *testing.T) {
				d := &flakyDial{fail: 100, err: dialErr}
				c := cc.client(WithHTTPClient(&http.Client{Transport: &http.Transport{DialContext: d.dial}}))

				err := c.Do(cc.request(t, t.Context()), nil)

				require.ErrorIs(t, err, dialErr)
				var ue *url.Error
				require.ErrorAs(t, err, &ue)
				assert.EqualValues(t, 3, d.calls.Load(), "the attempts stay limited")
			})
		}
	}
}

// A TLS handshake that fails comes before the request too.
func TestNetworkFailure_handshake(t *testing.T) {
	var served, attempts atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) }))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	defer srv.Close()
	cc := callClass{method: http.MethodPost, body: true, marked: true}
	tr := &http.Transport{} // does not trust the server
	c := cc.client(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: tr}),
		WithRequestHook(func(*http.Request) { attempts.Add(1) }))

	require.Error(t, c.Do(cc.request(t, t.Context()), nil))
	assert.EqualValues(t, 3, attempts.Load())
	assert.Zero(t, served.Load())
}

// roundTripFunc is a transport.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The error alone does not say that nothing was sent: a transport of the
// caller's may send the request and then fail to connect for something else.
func TestNetworkFailure_connectErrorAfterSending(t *testing.T) {
	var served atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	refused := connectFailures["refused"]
	broken := &http.Transport{DialContext: (&flakyDial{fail: 100, err: refused}).dial}
	for name, rt := range map[string]http.RoundTripper{
		"sent, then a second connection refused": roundTripFunc(func(r *http.Request) (*http.Response, error) {
			resp, err := http.DefaultTransport.RoundTrip(r)
			if err != nil {
				return nil, err
			}
			_ = resp.Body.Close()
			again := r.Clone(r.Context())
			again.Body = http.NoBody

			return broken.RoundTrip(again)
		}),
		"an unknown transport": roundTripFunc(func(r *http.Request) (*http.Response, error) {
			served.Add(1)

			return nil, refused
		}),
	} {
		for _, marked := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				served.Store(0)
				cc := callClass{method: http.MethodPost, body: true, marked: marked}
				c := cc.client(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: rt}))

				require.ErrorIs(t, c.Do(cc.request(t, t.Context()), nil), refused)
				assert.EqualValues(t, 1, served.Load())
			})
		}
	}
}

// An attempt that could not connect leaves the rules of the next one as they
// are: a write that reached the server is not sent again.
func TestNetworkFailure_connectThen503(t *testing.T) {
	for _, cc := range callClasses {
		if cc.method != http.MethodPost || cc.key || cc.read || cc.unsafe && !cc.marked {
			continue
		}
		t.Run(cc.name, func(t *testing.T) {
			var served atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				served.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer srv.Close()
			d := &flakyDial{fail: 1, err: connectFailures["refused"]}
			c := cc.client(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: &http.Transport{DialContext: d.dial}}))

			err := c.Do(cc.request(t, t.Context()), nil)

			var api *APIError
			require.ErrorAs(t, err, &api)
			assert.Equal(t, 503, api.StatusCode)
			require.NotErrorIs(t, err, connectFailures["refused"])
			assert.EqualValues(t, 1, served.Load())
		})
	}
}

// The pauses are those after a 5xx, and WithRetry(1, 0, 0) turns the repeats
// off.
func TestNetworkFailure_pausesAndOff(t *testing.T) {
	reset := errors.New("connection reset")
	synctest.Test(t, func(t *testing.T) {
		var at []time.Time
		d := doerFunc(func(*http.Request) (*http.Response, error) {
			at = append(at, time.Now())

			return nil, reset
		})
		require.ErrorIs(t, New(WithHTTPDoer(d)).Do(getReq(t), nil), reset)
		require.Len(t, at, 3)
		for i, whole := range []time.Duration{500 * time.Millisecond, time.Second} {
			pause := at[i+1].Sub(at[i])
			assert.GreaterOrEqual(t, pause, whole/2)
			assert.LessOrEqual(t, pause, whole)
		}

		at = nil
		require.ErrorIs(t, New(WithHTTPDoer(d), WithRetry(1, 0, 0)).Do(getReq(t), nil), reset)
		assert.Len(t, at, 1)
	})
	dial := &flakyDial{fail: 100, err: connectFailures["refused"]}
	c := New(WithRetry(1, 0, 0), WithHTTPClient(&http.Client{Transport: &http.Transport{DialContext: dial.dial}}))
	require.Error(t, c.Do(getReq(t), nil))
	assert.EqualValues(t, 1, dial.calls.Load())
}

// The caller's own context ends the call. The timeout of one attempt does
// not.
func TestNetworkFailure_contextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		hang := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			<-r.Context().Done()

			return nil, r.Context().Err()
		})
		c := New(WithHTTPClient(&http.Client{Transport: hang, Timeout: 10 * time.Second}))

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := c.Do(getReq(t).WithContext(ctx), nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NotContains(t, err.Error(), "retry")
		assert.Equal(t, 1, calls)

		calls = 0
		ctx, cancel = context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		err = c.Do(getReq(t).WithContext(ctx), nil)
		require.ErrorIs(t, err, context.Canceled)
		assert.NotContains(t, err.Error(), "retry")
		assert.Equal(t, 1, calls)

		calls = 0
		var ne net.Error
		require.ErrorAs(t, c.Do(getReq(t), nil), &ne)
		assert.True(t, ne.Timeout())
		assert.Equal(t, 3, calls)

		// A pause that cannot end before the deadline is not begun.
		calls = 0
		ctx, cancel = context.WithTimeout(t.Context(), 10*time.Second+100*time.Millisecond)
		defer cancel()
		start := time.Now()
		err = c.Do(getReq(t).WithContext(ctx), nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 1, calls)
		assert.Equal(t, 10*time.Second, time.Since(start))
	})
}

// Every attempt takes a token of the limiter.
func TestNetworkFailure_everyAttemptAsksTheLimiter(t *testing.T) {
	lim := &failFrom{n: 100}
	c := New(WithRetry(3, time.Millisecond, time.Millisecond), WithRateLimiter(lim),
		WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("reset") })))
	require.Error(t, c.Do(getReq(t), nil))
	assert.Equal(t, 3, lim.calls)
}

// A write that could not connect has no unknown outcome.
func TestNetworkFailure_couldNotConnectIsSettled(t *testing.T) {
	d := &flakyDial{fail: 100, err: connectFailures["refused"]}
	c := New(WithRetry(3, time.Millisecond, time.Millisecond), WithHTTPClient(&http.Client{Transport: &http.Transport{DialContext: d.dial}}))
	ctx, call := notsent.Track(t.Context())
	require.Error(t, c.Do(callClass{method: http.MethodPost, body: true}.request(t, ctx), nil))
	assert.False(t, call.Unsettled())
	assert.False(t, call.EarlierMayBeDone())
}

// A transport of the caller's that reads the body before it connects, to sign
// it for example, gets the whole body on the next attempt too, if the call
// may be repeated.
func TestNetworkFailure_bodyReadBeforeConnecting(t *testing.T) {
	for _, cc := range callClasses {
		if !cc.body || cc.afterNetwork == 1 {
			continue
		}
		t.Run(cc.name, func(t *testing.T) {
			var got atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got.Store(string(b))
			}))
			defer srv.Close()
			d := &flakyDial{fail: 1, err: connectFailures["refused"]}
			base := &http.Transport{DialContext: d.dial}
			defer base.CloseIdleConnections()
			signing := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				b, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				out := r.Clone(r.Context())
				out.Body, out.ContentLength = io.NopCloser(strings.NewReader(string(b))), int64(len(b))

				return base.RoundTrip(out)
			})
			c := cc.client(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: signing}))

			require.NoError(t, c.Do(cc.request(t, t.Context()), nil))
			assert.Equal(t, cc.wantBody(), got.Load())
		})
	}
}
