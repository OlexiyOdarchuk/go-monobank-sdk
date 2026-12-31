package bodyread

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type writer struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (w *writer) SetReadDeadline(d time.Time) error { w.deadlines = append(w.deadlines, d); return nil }

func TestDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, timeout := range []time.Duration{0, time.Second, -1} {
			w := &writer{ResponseRecorder: httptest.NewRecorder()}
			now := time.Now()
			b, err := Read(w, httptest.NewRequest("POST", "/", strings.NewReader("ok")), 2, timeout)
			require.NoError(t, err)
			require.Equal(t, "ok", string(b))
			if timeout < 0 {
				require.Empty(t, w.deadlines)
				continue
			}
			if timeout == 0 {
				timeout = 10 * time.Second
			}
			require.Equal(t, []time.Time{now.Add(timeout), {}}, w.deadlines)
		}
	})
}

type failingWriter struct{ *httptest.ResponseRecorder }

func (failingWriter) SetReadDeadline(time.Time) error { return errors.New("no deadline now") }

// Whatever the error of SetReadDeadline, the request is served.
func TestDeadlineThatCannotBeSet(t *testing.T) {
	for _, w := range []http.ResponseWriter{httptest.NewRecorder(), failingWriter{httptest.NewRecorder()}} {
		b, err := Read(w, httptest.NewRequest("POST", "/", strings.NewReader("ok")), 2, 0)
		require.NoError(t, err)
		require.Equal(t, "ok", string(b))
	}
}

// After the body is read the limit no longer applies to the handler.
func TestDeadlineIsRemovedAfterTheRead(t *testing.T) {
	const limit = time.Second
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprint("h2=", h2), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, err := Read(w, r, 2, limit)
				if err != nil {
					t.Errorf("read: %v", err)
				}
				select {
				case <-r.Context().Done():
					t.Error("the request's context ended with the limit")
				case <-time.After(limit + limit/2):
				}
			}))
			srv.EnableHTTP2 = h2
			srv.StartTLS()
			defer srv.Close()
			resp, err := srv.Client().Post(srv.URL, "", strings.NewReader("ok"))
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
		})
	}
}

func TestStalledBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := Read(w, r, 64, 20*time.Millisecond)
		w.WriteHeader(Status(err))
	}))
	defer srv.Close()
	c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(2*time.Second)))
	_, err = fmt.Fprint(c, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 3\r\n\r\nx")
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 408, resp.StatusCode)
	require.True(t, resp.Close)
}

// The handler closes the HTTP/1 connection after any body that was not read
// to the end, and only then.
func TestConnectionCloses(t *testing.T) {
	for _, tt := range []struct {
		name string
		body io.Reader
		want string
	}{
		{"read whole", strings.NewReader("ok"), ""},
		{"timeout", iotest.ErrReader(os.ErrDeadlineExceeded), "close"},
		{"cut off", iotest.ErrReader(io.ErrUnexpectedEOF), "close"},
		{"too large", strings.NewReader("larger"), "close"},
	} {
		for proto, want := range map[int]string{1: tt.want, 2: ""} {
			// Whether or not the handler has a limit of its own.
			for _, timeout := range []time.Duration{0, -1} {
				w := &writer{ResponseRecorder: httptest.NewRecorder()}
				r := httptest.NewRequest("POST", "/", tt.body)
				if s, ok := tt.body.(*strings.Reader); ok {
					_, err := s.Seek(0, io.SeekStart)
					require.NoError(t, err)
				}
				r.ProtoMajor = proto
				_, err := Read(w, r, 2, timeout)
				require.Equal(t, tt.want != "", err != nil, tt.name)
				require.Equal(t, want, w.Header().Get("Connection"), "%s, HTTP/%d", tt.name, proto)
			}
		}
	}
}

// What middleware put into Connection comes back once the body was read.
func TestConnectionOfMiddleware(t *testing.T) {
	for body, want := range map[string][]string{"ok": {"X-Hop", "keep-alive"}, "larger": {"close"}} {
		w := &writer{ResponseRecorder: httptest.NewRecorder()}
		w.Header()["Connection"] = []string{"X-Hop", "keep-alive"}
		_, err := Read(w, httptest.NewRequest("POST", "/", strings.NewReader(body)), 2, 0)
		require.Equal(t, body == "larger", err != nil)
		require.Equal(t, want, w.Header()["Connection"], body)
	}
}

// A body over the limit is told from one that did not arrive.
func TestOversizeKeepsItsText(t *testing.T) {
	w := &writer{ResponseRecorder: httptest.NewRecorder()}
	r := httptest.NewRequest("POST", "/", strings.NewReader("larger"))
	r.ContentLength = -1
	_, err := Read(w, r, 2, 0)
	require.EqualError(t, err, "http: request body too large")
}

// Middleware may wrap a body of no bytes, so that it is no longer
// http.NoBody.
func TestWrappedEmptyBodyLeavesTheConnectionOpen(t *testing.T) {
	w := &writer{ResponseRecorder: httptest.NewRecorder()}
	r := httptest.NewRequest("POST", "/", io.NopCloser(strings.NewReader("")))
	r.ContentLength = 0
	Begin(w, r, 0)
	require.Empty(t, w.Header().Get("Connection"))
}

type wrappedResponse struct{ http.ResponseWriter }

func (w wrappedResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// The server does not wait for the rest of an oversized body, whichever
// deadline applies.
func TestOversizeBehindMiddleware(t *testing.T) {
	// net/http lingers for 500 ms on a connection it closes with input
	// unread, and Close waits for it: once at the end, not per case.
	atTheEnd := t.Cleanup
	for _, tt := range []struct{ own, server time.Duration }{
		{own: 5 * time.Second},
		{own: -1},
		{own: 5 * time.Second, server: 3 * time.Second},
		{own: -1, server: 3 * time.Second},
	} {
		t.Run(fmt.Sprintf("own %v server %v", tt.own, tt.server), func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, err := Read(wrappedResponse{w}, r, 2, tt.own)
				var tooLarge *http.MaxBytesError
				if !errors.As(err, &tooLarge) {
					t.Errorf("expected body limit error, got %v", err)
				}
				w.WriteHeader(http.StatusRequestEntityTooLarge)
			}))
			srv.Config.ReadTimeout = tt.server
			srv.Start()
			c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
			require.NoError(t, err)
			atTheEnd(srv.Close)
			defer c.Close()
			require.NoError(t, c.SetDeadline(time.Now().Add(10*time.Second)))
			start := time.Now()
			// Leave unread bytes so net/http would have to wait to reuse the connection.
			_, err = fmt.Fprint(c, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 5\r\n\r\nabc")
			require.NoError(t, err)
			resp, err := http.ReadResponse(bufio.NewReader(c), nil)
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
			require.True(t, resp.Close)
			require.Less(t, time.Since(start), 2*time.Second)
		})
	}
}

func TestServerReadTimeout(t *testing.T) {
	for _, tc := range []struct {
		server   time.Duration
		override bool
	}{
		{time.Second, false}, {10 * time.Second, false}, {time.Minute, true}, {0, true},
	} {
		req := httptest.NewRequest("POST", "/", strings.NewReader("ok"))
		ctx := context.WithValue(req.Context(), http.ServerContextKey, &http.Server{ReadTimeout: tc.server})
		w := &writer{ResponseRecorder: httptest.NewRecorder()}
		b, err := Read(w, req.WithContext(ctx), 64, 0)
		require.NoError(t, err)
		require.Equal(t, "ok", string(b))
		require.Equal(t, tc.override, len(w.deadlines) > 0, "server timeout %v", tc.server)
	}
}

// Empty reads nothing of a body with a Content-Length, at most a byte of
// another one, and waits a second for it.
func TestEmpty(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			body   string
			length int64
			empty  bool
			left   string
		}{
			{"", 0, true, ""}, {"", -1, true, ""}, {"", 2, false, ""}, {"ok", 2, false, "ok"}, {"ok", -1, false, "k"},
		} {
			w := &writer{ResponseRecorder: httptest.NewRecorder()}
			body := strings.NewReader(tc.body)
			r := httptest.NewRequest("POST", "/", io.NopCloser(body))
			r.ContentLength = tc.length
			now := time.Now()
			require.Equal(t, tc.empty, Begin(w, r, -1).Empty(), "%+v", tc)
			left, err := io.ReadAll(body)
			require.NoError(t, err)
			require.Equal(t, tc.left, string(left))
			require.Equal(t, !tc.empty, w.Header().Get("Connection") == "close", "%+v", tc)
			switch {
			case tc.length >= 0:
				require.Empty(t, w.deadlines)
			case tc.empty:
				require.Equal(t, []time.Time{now.Add(time.Second), {}}, w.deadlines)
			default:
				require.Equal(t, []time.Time{now.Add(time.Second)}, w.deadlines)
			}
		}
		// A body that broke off is not an empty one.
		r := httptest.NewRequest("POST", "/", iotest.ErrReader(io.ErrUnexpectedEOF))
		r.ContentLength = -1
		require.False(t, Begin(httptest.NewRecorder(), r, 0).Empty())
	})
}

// Empty never waits past a shorter limit: that of the application, counted
// from Begin, or the server's own, whose deadline stays in force.
func TestEmptyKeepsAShorterLimit(t *testing.T) {
	for _, tc := range []struct {
		own, server, before time.Duration
		want                time.Duration // from Begin, 0 for the server's deadline
	}{
		{own: 200 * time.Millisecond, want: 200 * time.Millisecond},
		{own: 200 * time.Millisecond, server: time.Minute, want: 200 * time.Millisecond},
		{own: 5 * time.Second, before: 4500 * time.Millisecond, want: 5 * time.Second},
		{own: 5 * time.Second, before: time.Second, want: 2 * time.Second},
		{want: time.Second},
		{own: -1, want: time.Second},
		{server: 200 * time.Millisecond},
		{own: -1, server: 200 * time.Millisecond},
		{own: 200 * time.Millisecond, server: 100 * time.Millisecond},
		{server: 5 * time.Second, want: time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			w := &writer{ResponseRecorder: httptest.NewRecorder()}
			r := httptest.NewRequest("POST", "/", io.NopCloser(strings.NewReader("x")))
			r.ContentLength = -1
			r = r.WithContext(context.WithValue(r.Context(), http.ServerContextKey, &http.Server{ReadTimeout: tc.server}))
			start := time.Now()
			b := Begin(w, r, tc.own)
			time.Sleep(tc.before)
			require.False(t, b.Empty())
			if tc.want == 0 {
				require.Empty(t, w.deadlines, "%+v", tc)
				return
			}
			require.Equal(t, tc.want, w.deadlines[len(w.deadlines)-1].Sub(start), "%+v", tc)
		})
	}
}

// The same on a connection, for a body that does not come.
func TestEmptyAnswersWithinAShorterLimit(t *testing.T) {
	for _, tc := range []struct{ own, server time.Duration }{
		{200 * time.Millisecond, 0}, {-1, 200 * time.Millisecond},
	} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !Begin(w, r, tc.own).Empty() {
				w.WriteHeader(http.StatusUnauthorized)
			}
		}))
		srv.Config.ReadTimeout = tc.server
		srv.Start()
		c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
		require.NoError(t, err)
		t.Cleanup(srv.Close)
		defer c.Close()
		require.NoError(t, c.SetDeadline(time.Now().Add(10*time.Second)))
		start := time.Now()
		_, err = fmt.Fprint(c, "POST / HTTP/1.1\r\nHost: test\r\nTransfer-Encoding: chunked\r\n\r\n")
		require.NoError(t, err)
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		require.Less(t, time.Since(start), 900*time.Millisecond, "%+v", tc)
	}
}
