package monobank

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/h2test"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
)

func bodyless(t *testing.T, ctx context.Context, method string) *http.Request { //nolint:revive // t first
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, "/x", http.NoBody)
	require.NoError(t, err)

	return req
}

var bodylessMethods = []string{http.MethodPost, http.MethodPatch}

// The transport follows the retry rules for a request without a body too,
// and the request looks as net/http writes it without the SDK.
func TestClient_Do_bodylessOverHTTP2(t *testing.T) {
	addKey := func(rt http.RoundTripper) http.RoundTripper {
		return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			r.Header.Set("Idempotency-Key", "k1")

			return rt.RoundTrip(r)
		})
	}
	contexts := map[string]context.Context{
		"unmarked": context.Background(),
		"marked":   noretry.With(context.Background()),
	}
	for faultName, fault := range h2test.Faults {
		t.Run(faultName+"/marked, RoundTripper adds a key", func(t *testing.T) {
			t.Parallel()
			srv := h2test.NewAlways(t, fault)
			hc := srv.Client(t)
			hc.Transport = addKey(hc.Transport)
			c := New(WithBaseURL(srv.URL), WithHTTPClient(hc))

			require.Error(t, c.Do(bodyless(t, contexts["marked"], http.MethodPost), nil))
			assert.Len(t, srv.Requests(), 1)
		})
		for _, method := range bodylessMethods {
			for ctxName, ctx := range contexts {
				t.Run(faultName+"/"+ctxName+" "+method, func(t *testing.T) {
					t.Parallel()
					srv := h2test.NewAlways(t, fault)
					c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client(t)))

					err := c.Do(bodyless(t, ctx, method), nil)

					require.Error(t, err)
					require.NotErrorIs(t, err, context.Canceled, "the caller canceled nothing")
					require.NotErrorIs(t, err, context.DeadlineExceeded)
					assert.Equal(t, []h2test.Request{{EndsWithHeaders: true, ZeroLength: true}}, srv.Requests())
				})
			}
		}
	}
}

// A 103 is not the response, so it does not allow a repeat.
func TestClient_Do_bodylessAfterInformationalResponse(t *testing.T) {
	srv := h2test.NewAlways(t, h2test.InformationalThenRefused)
	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client(t)))

	require.Error(t, c.Do(bodyless(t, context.Background(), http.MethodPost), nil))
	assert.Len(t, srv.Requests(), 1)
}

func TestClient_Do_bodylessOverHTTP1(t *testing.T) {
	for _, method := range bodylessMethods {
		t.Run(method, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = l.Close() })
			got := make(chan string, 1)
			go func() {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				r := bufio.NewReader(conn)
				var head strings.Builder
				for {
					line, err := r.ReadString('\n')
					head.WriteString(line)
					if err != nil || line == "\r\n" {
						break
					}
				}
				got <- head.String()
				_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}")
			}()
			c := New(WithBaseURL("http://"+l.Addr().String()),
				WithHTTPClient(&http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}))

			require.NoError(t, c.Do(bodyless(t, context.Background(), method), nil))

			head := <-got
			assert.Contains(t, head, "\r\nContent-Length: 0\r\n")
			assert.NotContains(t, head, "Transfer-Encoding")
		})
	}
}

// failingConn fails every write once broken is set, before a byte is sent.
type failingConn struct {
	net.Conn
	broken atomic.Bool
}

func (c *failingConn) Write(p []byte) (int, error) {
	if c.broken.Load() {
		return 0, errors.New("broken")
	}

	return c.Conn.Write(p)
}

// A connection that breaks before anything is written lets the transport
// take another one, as it does without the SDK.
func TestClient_Do_repeatAllowedWhenNothingWritten(t *testing.T) {
	for name, cc := range map[string]callClass{
		"POST without a body":         {method: http.MethodPost},
		"DELETE":                      {method: http.MethodDelete},
		"DELETE with a body":          {method: http.MethodDelete, body: true},
		"PUT":                         {method: http.MethodPut, body: true},
		"POST with WithUnsafeRetries": {method: http.MethodPost, body: true, unsafe: true},
	} {
		t.Run(name, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
				}
				_, _ = io.WriteString(w, "{}")
			}))
			t.Cleanup(srv.Close)
			var conns []*failingConn // dials happen one at a time
			tr := &http.Transport{MaxConnsPerHost: 1, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				conns = append(conns, &failingConn{Conn: conn})

				return conns[len(conns)-1], nil
			}}
			t.Cleanup(tr.CloseIdleConnections)
			c := cc.client(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: tr, Timeout: 5 * time.Second}), WithRetry(1, 0, 0))
			require.NoError(t, c.Do(bodyless(t, context.Background(), http.MethodGet), nil))
			require.Len(t, conns, 1)
			conns[0].broken.Store(true)

			require.NoError(t, c.Do(cc.request(t, t.Context()), nil))

			assert.Equal(t, int32(1), writes.Load())
			assert.Len(t, conns, 2)
		})
	}
}

// http2Server answers with h over HTTP/2.
func http2Server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv
}

// resendAfter401 is a caller's RoundTripper that sends a request again
// after a 401, as one that refreshes a token does.
func resendAfter401(base http.RoundTripper) http.RoundTripper {
	return roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := base.RoundTrip(r)
		if err != nil || resp.StatusCode != http.StatusUnauthorized {
			return resp, err
		}
		_ = resp.Body.Close()

		return base.RoundTrip(r)
	})
}

func TestClient_Do_bodylessResentByRoundTripperAfterResponse(t *testing.T) {
	var n atomic.Int32
	srv := http2Server(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}
		_, _ = io.WriteString(w, "{}")
	})
	c := New(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: resendAfter401(srv.Client().Transport)}))

	require.NoError(t, c.Do(bodyless(t, context.Background(), http.MethodPost), nil))
	assert.Equal(t, int32(2), n.Load())
}

// delayedConn holds each write back after it is done, so the answer can
// arrive before the transport reports the headers as written.
type delayedConn struct{ net.Conn }

func (c delayedConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	time.Sleep(10 * time.Millisecond)

	return n, err
}

func TestClient_Do_bodylessResentAfterFastResponse(t *testing.T) {
	var n atomic.Int32
	srv := http2Server(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1)%2 == 1 {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = io.WriteString(w, "{}")
	})
	base, ok := srv.Client().Transport.(*http.Transport)
	require.True(t, ok)
	tr := &http.Transport{
		TLSClientConfig:   base.TLSClientConfig.Clone(),
		ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}

			return delayedConn{conn}, nil
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	c := New(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: resendAfter401(tr)}))

	for range 20 {
		require.NoError(t, c.Do(bodyless(t, context.Background(), http.MethodPost), nil))
	}
}

// The guard's context ends with the call, so it holds no resources of
// the caller's context afterwards.
func TestClient_Do_bodylessContextEndsWithCall(t *testing.T) {
	var sent context.Context
	c := New(WithBaseURL("https://example.test"), WithHTTPClient(&http.Client{Transport: roundTripperFunc(
		func(r *http.Request) (*http.Response, error) {
			sent = r.Context()

			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
		})}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, c.Do(bodyless(t, ctx, http.MethodPost), nil))

	require.NotNil(t, sent)
	require.ErrorIs(t, sent.Err(), context.Canceled)
	assert.NoError(t, ctx.Err())
}

// The guard's context lives until the response body is read.
func TestClient_Do_bodylessReadsWholeResponse(t *testing.T) {
	want := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MiB
	srv := http2Server(t, func(w http.ResponseWriter, _ *http.Request) {
		for chunk := want; len(chunk) > 0; chunk = chunk[len(want)/4:] {
			_, _ = w.Write(chunk[:len(want)/4])
			_ = http.NewResponseController(w).Flush()
			time.Sleep(5 * time.Millisecond)
		}
	})
	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

	var got bytes.Buffer
	require.NoError(t, c.Do(bodyless(t, context.Background(), http.MethodPost), &got))
	assert.True(t, bytes.Equal(want, got.Bytes()))
}

// The caller's own cancellation and deadline end the call and are
// reported as such.
func TestClient_Do_bodylessCallerContext(t *testing.T) {
	started := make(chan struct{}, 2)
	srv := http2Server(t, func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	})
	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	require.ErrorIs(t, c.Do(bodyless(t, ctx, http.MethodPost), nil), context.Canceled)

	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, c.Do(bodyless(t, ctx, http.MethodPost), nil), context.DeadlineExceeded)
}
