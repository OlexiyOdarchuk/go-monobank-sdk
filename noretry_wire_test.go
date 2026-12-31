package monobank

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
)

// dropServer answers "/warm" normally, so the client keeps the
// connection, and drops the first request to "/target" it gets without
// any response: it reads the request and closes the connection. A
// later request to "/target" is answered. With reset the close is a TCP
// reset, otherwise a clean EOF; net/http treats the two differently,
// and both must be covered.
type dropServer struct {
	*httptest.Server

	target atomic.Int32 // requests to /target the server has seen

	mu       sync.Mutex
	warmAddr string   // remote address of the /warm request
	addrs    []string // remote addresses of the /target requests, in order
	shape    []string // body framing the server saw on /target, in order
}

func newDropServer(t *testing.T, reset bool) *dropServer {
	t.Helper()
	s := &dropServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/warm", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.warmAddr = r.RemoteAddr
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"message":"ok"}`))
	})
	mux.HandleFunc("/target", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		n := s.target.Add(1)
		s.mu.Lock()
		s.addrs = append(s.addrs, r.RemoteAddr)
		// A body-less GET has no framing: ContentLength is 0 and there
		// is no Transfer-Encoding. Anything else means the request on
		// the wire is not the plain GET the caller built.
		shape := "plain"
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			shape = "framed"
		}
		s.shape = append(s.shape, shape)
		s.mu.Unlock()
		if n > 1 {
			_, _ = w.Write([]byte(`{"message":"ok"}`))

			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer does not support Hijack")

			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)

			return
		}
		if tcp, ok := conn.(*net.TCPConn); ok && reset {
			_ = tcp.SetLinger(0)
		}
		_ = conn.Close()
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)

	return s
}

// reused reports whether the first /target request came on the
// connection the /warm request used. The test is about a reused
// connection: on a new one net/http never retries.
func (s *dropServer) reused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.addrs) > 0 && s.warmAddr != "" && s.addrs[0] == s.warmAddr
}

func (s *dropServer) shapes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.shape...)
}

// reset forgets what the server saw on /target, so one server can serve
// several cases.
func (s *dropServer) reset() {
	s.target.Store(0)
	s.mu.Lock()
	s.addrs, s.shape = nil, nil
	s.mu.Unlock()
}

// do sends a warm-up request, so the client has a connection to reuse,
// and then the request mk builds, which must go to /target. net/http
// puts a connection back in its idle pool a moment after the response
// is read, so under load the second request can dial a new one, and
// net/http never replays a request after a new connection fails. Then
// the case is not what the test is about, and do starts over, until the
// request comes on the reused connection. It returns that attempt's
// error; the server's counters describe that attempt only.
func (s *dropServer) do(t *testing.T, c Client, mk func() *http.Request) error {
	t.Helper()
	for range 100 {
		s.reset()
		warm, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/warm", http.NoBody)
		require.NoError(t, err)
		require.NoError(t, c.Do(warm, nil, http.StatusOK))

		err = c.Do(mk(), nil, http.StatusOK)
		if s.reused() {
			return err
		}
	}
	require.FailNow(t, "the request never came on a reused connection")

	return nil
}

// getTarget builds a GET to /target, marked or not.
func getTarget(t *testing.T, marked bool) *http.Request {
	t.Helper()
	ctx := context.Background()
	if marked {
		ctx = noretry.With(ctx)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/target", http.NoBody)
	require.NoError(t, err)

	return req
}

// clients are the ways a caller can bring their own transport. The
// SDK must not depend on it being a plain *http.Transport, so the
// guarantee is checked for each.
func clients(s *dropServer) map[string]func() Client {
	return map[string]func() Client{
		"default client": func() Client {
			return New(WithBaseURL(s.URL), WithHTTPClient(&http.Client{Transport: &http.Transport{}}))
		},
		"own transport": func() Client {
			tr := &http.Transport{MaxIdleConns: 1, IdleConnTimeout: time.Minute}

			return New(WithBaseURL(s.URL), WithHTTPClient(&http.Client{Transport: tr, Timeout: 5 * time.Second}))
		},
		"wrapped round tripper": func() Client {
			base := &http.Transport{}
			wrap := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return base.RoundTrip(r)
			})

			return New(WithBaseURL(s.URL), WithHTTPClient(&http.Client{Transport: wrap}))
		},
		"WithRoundTripper": func() Client {
			return New(WithBaseURL(s.URL), WithRoundTripper(&http.Transport{}))
		},
	}
}

// A marked GET on a reused connection that the server drops without a
// response reaches the server once and returns an error: net/http must
// not send it again on a new connection.
func TestClient_Do_markedGetIsNotReplayedByTransport(t *testing.T) {
	for _, reset := range []bool{false, true} {
		name := "eof"
		if reset {
			name = "reset"
		}
		t.Run(name, func(t *testing.T) {
			srv := newDropServer(t, reset)
			for clientName, build := range clients(srv) {
				t.Run(clientName, func(t *testing.T) {
					err := srv.do(t, build(), func() *http.Request { return getTarget(t, true) })

					require.Error(t, err)
					assert.Equal(t, int32(1), srv.target.Load(), "a marked request must reach the server once")
					assert.Equal(t, []string{"plain"}, srv.shapes(),
						"a marked GET must look the same on the wire as any other GET")
				})
			}
		})
	}
}

// The same setup without the mark: net/http replays the GET on a new
// connection and the call succeeds. The SDK's own loop retries only
// 5xx and 429 and is switched off here, so the replay is net/http's.
// This is why the test above fails for the mark and for nothing else.
func TestClient_Do_unmarkedGetIsReplayedByTransport(t *testing.T) {
	for _, reset := range []bool{false, true} {
		name := "eof"
		if reset {
			name = "reset"
		}
		t.Run(name, func(t *testing.T) {
			srv := newDropServer(t, reset)
			c := New(
				WithBaseURL(srv.URL),
				WithHTTPClient(&http.Client{Transport: &http.Transport{}}),
				WithRetry(1, time.Millisecond, time.Millisecond),
			)

			require.NoError(t, srv.do(t, c, func() *http.Request { return getTarget(t, false) }))

			assert.Equal(t, int32(2), srv.target.Load(), "an ordinary GET is replayed by net/http")
		})
	}
}

// replayCases are requests that differ in what net/http looks at when
// it decides to send one again: the method, an idempotency header and
// the body. replayed is what the transport does with the request
// without the mark. A marked request must reach the server once in every case.
var replayCases = []struct {
	name     string
	method   string
	header   string // an idempotency header to set, if any: its name, or "name:" for an empty value
	body     string
	replayed bool // net/http sends the unmarked request again
	framed   bool // the mark changes how the body-less request is framed
}{
	{"GET", http.MethodGet, "", "", true, false},
	{"HEAD", http.MethodHead, "", "", true, false},
	{"OPTIONS", http.MethodOptions, "", "", true, false},
	{"DELETE", http.MethodDelete, "", "", false, false},
	{"DELETE with Idempotency-Key", http.MethodDelete, "Idempotency-Key", "", false, false},
	{"DELETE with an empty Idempotency-Key", http.MethodDelete, "Idempotency-Key:", "", false, false},
	{"DELETE with an empty X-Idempotency-Key", http.MethodDelete, "X-Idempotency-Key:", "", false, false},
	{"PUT with an empty Idempotency-Key and a body", http.MethodPut, "Idempotency-Key:", `{"a":1}`, false, false},
	{"POST with a body", http.MethodPost, "", `{"a":1}`, false, false},
	{"POST with Idempotency-Key and a body", http.MethodPost, "Idempotency-Key", `{"a":1}`, false, false},
	{"PUT with X-Idempotency-Key and a body", http.MethodPut, "X-Idempotency-Key", `{"a":1}`, false, false},
	{"POST, no body", http.MethodPost, "", "", false, false},
	{"POST with Idempotency-Key, no body", http.MethodPost, "Idempotency-Key", "", true, true},
}

func replayRequest(t *testing.T, method, header, body string, marked bool) *http.Request {
	t.Helper()
	ctx := context.Background()
	if marked {
		ctx = noretry.With(ctx)
	}
	var rd io.Reader = http.NoBody
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "/target", rd)
	require.NoError(t, err)
	if name, empty := strings.CutSuffix(header, ":"); empty {
		req.Header.Set(name, "")
	} else if header != "" {
		req.Header.Set(header, "k1")
	}

	return req
}

// The mark holds for every request net/http would send again, not only
// a plain GET.
func TestClient_Do_markedRequestIsNotReplayedByTransport(t *testing.T) {
	srv := newDropServer(t, false)
	for _, tc := range replayCases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: &http.Transport{}}),
				WithRetry(1, time.Millisecond, time.Millisecond))

			err := srv.do(t, c, func() *http.Request {
				return replayRequest(t, tc.method, tc.header, tc.body, true)
			})

			require.Error(t, err)
			assert.Equal(t, int32(1), srv.target.Load())
			switch {
			case tc.framed:
				assert.Equal(t, []string{"framed"}, srv.shapes(), "see DisableReplay")
			case tc.body == "":
				assert.Equal(t, []string{"plain"}, srv.shapes(),
					"a body-less marked request must look the same on the wire as without the mark")
			}
		})
	}
}

// Without the mark net/http replays what replayCases say.
func TestClient_Do_unmarkedRequestReplayRules(t *testing.T) {
	srv := newDropServer(t, false)
	for _, tc := range replayCases {
		t.Run(tc.name, func(t *testing.T) {
			c := New(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: &http.Transport{}}),
				WithRetry(1, time.Millisecond, time.Millisecond))

			err := srv.do(t, c, func() *http.Request {
				return replayRequest(t, tc.method, tc.header, tc.body, false)
			})

			if tc.replayed {
				require.NoError(t, err)
				assert.Equal(t, int32(2), srv.target.Load())

				return
			}
			require.Error(t, err)
			assert.Equal(t, int32(1), srv.target.Load())
		})
	}
}

// A caller's RoundTripper may add an idempotency header to the requests
// it passes on, which makes net/http deem a body-less DELETE replayable.
// The mark must hold for such a method then too: DisableReplay runs
// before the RoundTripper, so it cannot look for the header.
func TestClient_Do_markedRequestWithKeyAddingRoundTripper(t *testing.T) {
	base := &http.Transport{}
	keyed := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set("Idempotency-Key", "k1")

		return base.RoundTrip(r)
	})
	newClient := func(srv *dropServer) Client {
		return New(WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Transport: keyed}),
			WithRetry(1, time.Millisecond, time.Millisecond))
	}
	srv := newDropServer(t, false)

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodDelete} {
		t.Run("marked "+method, func(t *testing.T) {
			err := srv.do(t, newClient(srv), func() *http.Request {
				return replayRequest(t, method, "", "", true)
			})

			require.Error(t, err)
			assert.Equal(t, int32(1), srv.target.Load())
		})
	}

	// A body-less POST or PATCH keeps its framing and is not sealed on
	// HTTP/1.1, so a key the caller's RoundTripper adds counts, as on any
	// other request (see noretry.Guard).
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run("marked "+method, func(t *testing.T) {
			err := srv.do(t, newClient(srv), func() *http.Request {
				return replayRequest(t, method, "", "", true)
			})

			require.NoError(t, err)
			assert.Equal(t, int32(2), srv.target.Load())
			assert.Equal(t, []string{"plain", "plain"}, srv.shapes())
		})
	}

	// The same DELETE without the mark is replayed, so the cases above
	// pass because of the mark and not because the setup is inert.
	t.Run("unmarked DELETE", func(t *testing.T) {
		err := srv.do(t, newClient(srv), func() *http.Request {
			return replayRequest(t, http.MethodDelete, "", "", false)
		})

		require.NoError(t, err)
		assert.Equal(t, int32(2), srv.target.Load())
	})
}

// A marked GET over HTTP/2 works: the server gets a GET with an empty
// body. Unlike HTTP/1, where the request on the wire is unchanged,
// HTTP/2 sends the empty body as a DATA frame that ends the stream, so
// the server sees an unknown length instead of 0. The price is that
// net/http's HTTP/2 transport no longer repeats such a request after a
// refused stream or a GOAWAY, which it does for any other GET; the
// retry of those cases cannot be shown with a net/http server.
func TestClient_Do_markedGetOverHTTP2(t *testing.T) {
	type seen struct {
		proto, method string
		body          int
	}
	got := make(chan seen, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- seen{proto: r.Proto, method: r.Method, body: len(body)}
		_, _ = w.Write([]byte(`{"message":"ok"}`))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	req, err := http.NewRequestWithContext(noretry.With(context.Background()),
		http.MethodGet, "/target", http.NoBody)
	require.NoError(t, err)

	var out testPayload
	require.NoError(t, c.Do(req, &out, http.StatusOK))
	assert.Equal(t, "ok", out.Message)
	assert.Equal(t, seen{proto: "HTTP/2.0", method: http.MethodGet}, <-got)
}
