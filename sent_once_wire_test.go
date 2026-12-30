package monobank

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/h2test"
)

// countAttempts counts the attempts of the client on their way to base.
func countAttempts(base http.RoundTripper, n *atomic.Int32) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n.Add(1)

		return base.RoundTrip(r)
	})
}

func forSentOnce(t *testing.T, test func(t *testing.T, cc callClass)) {
	t.Helper()
	for _, cc := range callClasses {
		if cc.marked {
			t.Run(cc.name, func(t *testing.T) { test(t, cc) })
		}
	}
}

// Once a connection was made, a call that is sent once is not repeated,
// however the exchange ends.
func TestSentOnce_http2(t *testing.T) {
	for name, fault := range map[string]h2test.Fault{
		"RST_STREAM PROTOCOL_ERROR": h2test.ResetProtocolError,
		"RST_STREAM REFUSED_STREAM": h2test.ResetRefusedStream,
		"RST_STREAM INTERNAL_ERROR": h2test.ResetInternalError,
		"RST_STREAM CANCEL":         h2test.ResetCancel,
		"GOAWAY":                    h2test.GoAway,
		"103, then REFUSED_STREAM":  h2test.InformationalThenRefused,
		"closed after the request":  h2test.CloseAfterRequest,
		"closed before the request": h2test.CloseBeforeRequest,
	} {
		t.Run(name, func(t *testing.T) {
			forSentOnce(t, func(t *testing.T, cc callClass) {
				// Every request meets the fault, so a repeat cannot hide in a success.
				srv := h2test.NewAlways(t, fault)
				hc := srv.Client(t)
				var attempts atomic.Int32
				hc.Transport = countAttempts(hc.Transport, &attempts)

				err := cc.client(WithBaseURL(srv.URL), WithHTTPClient(hc)).Do(cc.request(t, t.Context()), nil)

				require.Error(t, err)
				assert.EqualValues(t, 1, attempts.Load())
				if fault == h2test.CloseBeforeRequest {
					assert.Empty(t, srv.Requests())
				} else {
					assert.Len(t, srv.Requests(), 1)
				}
			})
		})
	}
}

// The same on HTTP/1.1 with a server that closes the connection before it
// has read anything, after the headers, and in the middle of its answer.
func TestSentOnce_http1(t *testing.T) {
	for name, serve := range map[string]func(net.Conn){
		"closed before the headers": func(net.Conn) {},
		"closed after the headers":  func(c net.Conn) { _, _ = c.Read(make([]byte, 4096)) },
		"closed in the status line": func(c net.Conn) {
			_, _ = c.Read(make([]byte, 4096))
			_, _ = io.WriteString(c, "HTTP/1.1 2")
		},
	} {
		t.Run(name, func(t *testing.T) {
			forSentOnce(t, func(t *testing.T, cc callClass) {
				l, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // a test listener
				require.NoError(t, err)
				defer l.Close()
				go func() {
					for {
						c, err := l.Accept()
						if err != nil {
							return
						}
						serve(c)
						_ = c.Close()
					}
				}()
				var attempts atomic.Int32
				tr := &http.Transport{}
				defer tr.CloseIdleConnections()

				err = cc.client(WithBaseURL("http://"+l.Addr().String()),
					WithHTTPClient(&http.Client{Transport: countAttempts(tr, &attempts)})).Do(cc.request(t, t.Context()), nil)

				require.Error(t, err)
				assert.EqualValues(t, 1, attempts.Load())
			})
		})
	}
}

// A proxy that refuses the tunnel leaves no connection to the bank, so
// nothing was sent. One that took the request itself did get it.
func TestSentOnce_proxy(t *testing.T) {
	forSentOnce(t, func(t *testing.T, cc callClass) {
		var tunnels, requests, attempts atomic.Int32
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodConnect {
				tunnels.Add(1)
				w.WriteHeader(http.StatusBadGateway)

				return
			}
			requests.Add(1)
			if conn, _, err := w.(http.Hijacker).Hijack(); assert.NoError(t, err) {
				_ = conn.Close()
			}
		}))
		defer proxy.Close()
		at, err := url.Parse(proxy.URL)
		require.NoError(t, err)
		tr := &http.Transport{Proxy: http.ProxyURL(at)}
		defer tr.CloseIdleConnections()
		hc := &http.Client{Transport: countAttempts(tr, &attempts)}

		require.Error(t, cc.client(WithBaseURL("https://bank.example"), WithHTTPClient(hc)).Do(cc.request(t, t.Context()), nil))
		assert.EqualValues(t, 3, tunnels.Load(), "no tunnel, nothing sent")
		assert.Zero(t, requests.Load())

		attempts.Store(0)
		require.Error(t, cc.client(WithBaseURL("http://bank.example"), WithInsecureBaseURL(true), WithHTTPClient(hc)).
			Do(cc.request(t, t.Context()), nil))
		assert.EqualValues(t, 1, attempts.Load())
		assert.EqualValues(t, 1, requests.Load(), "the proxy got the request")
	})
}
