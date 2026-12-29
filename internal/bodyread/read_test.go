package bodyread

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

func TestUnsupportedWriter(t *testing.T) {
	b, err := Read(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader("ok")), 2, 0)
	require.NoError(t, err)
	require.Equal(t, "ok", string(b))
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
}

type wrappedResponse struct{ http.ResponseWriter }

func (w wrappedResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestOversizeBehindMiddleware(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := Read(wrappedResponse{w}, r, 2, 50*time.Millisecond)
		var tooLarge *http.MaxBytesError
		if !errors.As(err, &tooLarge) {
			t.Errorf("expected body limit error, got %v", err)
		}
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	}))
	defer srv.Close()
	c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(2*time.Second)))
	// Leave unread bytes so net/http would have to wait to reuse the connection.
	_, err = fmt.Fprint(c, "POST / HTTP/1.1\r\nHost: test\r\nContent-Length: 5\r\n\r\nabc")
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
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
