package bodyread_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// receivers are the endpoints that receive requests of the bank.
func receivers(t *testing.T, limit time.Duration) []endpoint {
	t.Helper()
	var out []endpoint
	for _, e := range endpoints(t, limit) {
		if !strings.HasPrefix(e.name, "relay ") {
			out = append(out, e)
		}
	}
	require.Len(t, out, 7)

	return out
}

// raw is a connection on which a test writes the bytes of a request.
type raw struct {
	*net.TCPConn
	t *testing.T
	r *bufio.Reader
}

func dial(t *testing.T, h http.Handler) *raw {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(7*time.Second)))

	return &raw{conn.(*net.TCPConn), t, bufio.NewReader(conn)}
}

// ask sends a head with the given lines and a part of a body.
func (c *raw) ask(method string, e *endpoint, header http.Header, lines, part string) {
	c.t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: test\r\n%s", method, e.path, lines)
	require.NoError(c.t, header.Write(&b))
	_, err := io.WriteString(c, b.String()+"\r\n"+part)
	require.NoError(c.t, err)
}

func (c *raw) answer(method string) *http.Response {
	c.t.Helper()
	resp, err := http.ReadResponse(c.r, &http.Request{Method: method})
	require.NoError(c.t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	require.NoError(c.t, resp.Body.Close())

	return resp
}

// want is what a receiver answers to a method. Only the personal API
// documents a check with GET; HEAD follows GET (RFC 9110, 9.3.2), and a 405
// needs Allow (RFC 9110, 15.5.6).
func want(name, method string) (status int, allow string) {
	if name != "webhook" {
		return http.StatusMethodNotAllowed, "POST"
	}
	if method == http.MethodGet || method == http.MethodHead {
		return http.StatusOK, ""
	}

	return http.StatusMethodNotAllowed, "GET, HEAD, POST"
}

func TestEveryReceiverAnswersOtherMethods(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, e := range receivers(t, time.Second) {
			srv := serve(t, e.handler, h2)
			for _, method := range []string{"GET", "HEAD", "PUT", "PATCH", "DELETE", "OPTIONS"} {
				t.Run(fmt.Sprintf("%s h2=%v %s", e.name, h2, method), func(t *testing.T) {
					req, err := http.NewRequest(method, srv.URL+e.path, http.NoBody)
					require.NoError(t, err)
					resp, err := srv.Client().Do(req)
					require.NoError(t, err)
					require.NoError(t, resp.Body.Close())
					status, allow := want(e.name, method)
					assert.Equal(t, status, resp.StatusCode)
					assert.Equal(t, allow, resp.Header.Get("Allow"))
					assert.False(t, resp.Close, "a request without a body leaves the connection open")
				})
			}
		}
	}
}

// An answer given before the body is read closes the connection. The server
// ends each one only when its limit is over, so the test waits for all of
// them together.
func TestEveryReceiverAnswersBeforeAnUnreadBody(t *testing.T) {
	const limit = 1500 * time.Millisecond
	type waiting struct {
		*raw
		name  string
		start time.Time
	}
	var conns []waiting
	for _, e := range receivers(t, limit) {
		for _, method := range []string{"GET", "HEAD", "PUT"} {
			for _, framing := range []string{"Content-Length: 100\r\n", "Transfer-Encoding: chunked\r\n"} {
				c := waiting{dial(t, e.handler), e.name + " " + method + " " + framing[:8], time.Now()}
				c.ask(method, &e, nil, framing, "1")
				resp := c.answer(method)
				status, _ := want(e.name, method)
				assert.Equal(t, status, resp.StatusCode, c.name)
				assert.True(t, resp.Close, "Connection: close, "+c.name)
				assert.Less(t, time.Since(c.start), limit, c.name)
				conns = append(conns, c)
			}
		}
	}
	require.Len(t, conns, 42)
	for _, c := range conns {
		_, err := c.r.ReadByte()
		require.ErrorIs(t, err, io.EOF, c.name)
		assert.Less(t, time.Since(c.start), 3*limit, "the connection ends, "+c.name)
	}
}

// The checks of a payment's headers come before its body is read.
func TestBusinessAnswersBeforeAnUnreadBodyOfAPost(t *testing.T) {
	const limit = 1500 * time.Millisecond
	for _, e := range receivers(t, limit) {
		if e.name != "business payment" {
			continue
		}
		c := dial(t, e.handler)
		start := time.Now()
		c.ask("POST", &e, nil, "Content-Length: 100\r\n", "1")
		resp := c.answer("POST")
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		assert.True(t, resp.Close, "Connection: close")
		assert.Less(t, time.Since(start), limit)
		_, err := c.r.ReadByte()
		require.ErrorIs(t, err, io.EOF)
		assert.Less(t, time.Since(start), 3*limit)
	}
}

// Over HTTP/2 only the stream ends: the next request uses the connection.
func TestEveryReceiverKeepsAnHTTP2Connection(t *testing.T) {
	for _, e := range receivers(t, 5*time.Second) {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			srv := serve(t, e.handler, true)
			reader, writer := io.Pipe()
			defer writer.Close()
			req, err := http.NewRequest(http.MethodPut, srv.URL+e.path, reader)
			require.NoError(t, err)
			start := time.Now()
			resp, err := srv.Client().Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
			assert.Less(t, time.Since(start), 4*time.Second)
			next := e.send(t, srv, true, strings.NewReader(e.body))
			assert.Equal(t, e.want, next.status)
			assert.True(t, next.reused, "on the same connection")
		})
	}
}

// An announced length over the limit is refused without waiting for it.
func TestEveryReceiverRefusesAnAnnouncedLengthAtOnce(t *testing.T) {
	for _, e := range receivers(t, 5*time.Second) {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			c := dial(t, e.handler)
			start := time.Now()
			c.ask("POST", &e, e.header, "Content-Length: 2097152\r\n", "")
			resp := c.answer("POST")
			assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
			assert.True(t, resp.Close, "Connection: close")
			assert.Less(t, time.Since(start), 2*time.Second)
			assert.EqualValues(t, 1, e.reports.Load(), "OnError")
		})
	}
}

// A body that does not arrive whole can arrive whole the next time. Only
// business says which answers it repeats a delivery after: 408 and not
// another 4xx.
func TestEveryReceiverAnswers408ToABrokenBody(t *testing.T) {
	for name, tc := range map[string]struct{ framing, body string }{
		"cut off":      {"Content-Length: 100\r\n", "1"},
		"broken chunk": {"Transfer-Encoding: chunked\r\n", "zz\r\n1\r\n0\r\n\r\n"},
		"cut chunk":    {"Transfer-Encoding: chunked\r\n", "5\r\n1"},
	} {
		for _, e := range receivers(t, 5*time.Second) {
			t.Run(e.name+" "+name, func(t *testing.T) {
				t.Parallel()
				c := dial(t, e.handler)
				c.ask("POST", &e, e.header, tc.framing, tc.body)
				require.NoError(t, c.CloseWrite())
				resp := c.answer("POST")
				assert.Equal(t, http.StatusRequestTimeout, resp.StatusCode)
				assert.True(t, resp.Close, "Connection: close")
				assert.EqualValues(t, 1, e.reports.Load(), "OnError")
			})
		}
	}
}

// net/http can quote a line of the request in the error of a read; OnError
// gets the kind of the error without it.
func TestEveryReceiverReportsABrokenBodyWithoutItsText(t *testing.T) {
	for _, e := range receivers(t, 5*time.Second) {
		t.Run(e.name, func(t *testing.T) {
			t.Parallel()
			c := dial(t, e.handler)
			c.ask("POST", &e, e.header, "Transfer-Encoding: chunked\r\n", "1\r\n{\r\n0\r\nQUOTED line without a colon\r\n\r\n")
			assert.Equal(t, http.StatusRequestTimeout, c.answer("POST").StatusCode)
			require.EqualValues(t, 1, e.reports.Load())
			err := *e.last.Load()
			for _, verb := range []string{"%v", "%+v", "%#v", "%q", "%d"} {
				assert.NotContains(t, fmt.Sprintf(verb, err), "QUOTED", verb)
			}
			assert.Contains(t, err.Error(), "the body did not arrive whole")
			_, ok := errors.AsType[textproto.ProtocolError](err)
			assert.True(t, ok, "the cause: %T", errors.Unwrap(err))
		})
	}
}
