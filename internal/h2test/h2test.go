// Package h2test is a small HTTP/2 server for this module's tests. It
// answers the first request with a frame a net/http server does not let
// a handler send, which is what net/http's own retry depends on.
package h2test

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Fault is how the server answers the first request.
type Fault int

const (
	// ResetProtocolError is RST_STREAM with PROTOCOL_ERROR.
	ResetProtocolError Fault = iota
	// ResetRefusedStream is RST_STREAM with REFUSED_STREAM.
	ResetRefusedStream
	// GoAway is GOAWAY with NO_ERROR and last stream 0.
	GoAway
	// InformationalThenRefused is a 103 response followed by RST_STREAM
	// with REFUSED_STREAM.
	InformationalThenRefused
	// ResetInternalError is RST_STREAM with INTERNAL_ERROR.
	ResetInternalError
	// ResetCancel is RST_STREAM with CANCEL.
	ResetCancel
	// CloseAfterRequest closes the connection once the request is read.
	CloseAfterRequest
	// CloseBeforeRequest closes every connection before any request is read.
	CloseBeforeRequest
)

// errClose makes serve close the connection.
var errClose = errors.New("h2test: close the connection")

// Faults names the faults without a response, for table tests.
var Faults = map[string]Fault{
	"RST_STREAM PROTOCOL_ERROR": ResetProtocolError,
	"RST_STREAM REFUSED_STREAM": ResetRefusedStream,
	"GOAWAY":                    GoAway,
}

// connTimeout bounds every connection, so a client that waits for more
// than the server sends fails its test instead of hanging it.
const connTimeout = 10 * time.Second

// Frame types, flags and error codes of RFC 9113.
const (
	frameData      = 0x0
	frameHeaders   = 0x1
	frameRSTStream = 0x3
	frameSettings  = 0x4
	frameGoAway    = 0x7

	flagAck        = 0x1 // SETTINGS
	flagEndStream  = 0x1 // DATA, HEADERS
	flagEndHeaders = 0x4 // HEADERS

	codeProtocolError = 0x1
	codeInternalError = 0x2
	codeRefusedStream = 0x7
	codeCancel        = 0x8

	prefaceLen = 24
	// status200 is ":status: 200" in HPACK's static table.
	status200 = 0x88
)

var (
	// status103 is ":status: 103" as an HPACK literal without indexing.
	status103 = []byte{0x08, 3, '1', '0', '3'}
	// zeroLength is "content-length: 0" as net/http's encoder writes it
	// on a new connection: a literal with indexing, name from the static
	// table.
	zeroLength = []byte{0x5c, 1, '0'}
)

// Request is what the server read of one request.
type Request struct {
	Body string
	// EndsWithHeaders is END_STREAM on HEADERS: no DATA frame follows.
	EndsWithHeaders bool
	// ZeroLength is a "content-length: 0" header. It is reliable for the
	// first request of a connection.
	ZeroLength bool
}

// Server applies a [Fault] to the first request it reads in full and
// answers the later ones with 200 and the body {}. One made by
// [NewAlways] applies it to every request.
type Server struct {
	URL string

	srv    *httptest.Server
	fault  Fault
	always bool

	mu       sync.Mutex
	requests []Request
}

// New starts a server that is closed when the test ends.
func New(t *testing.T, fault Fault) *Server {
	t.Helper()

	return start(t, &Server{fault: fault})
}

// NewAlways starts a server that applies fault to every request.
func NewAlways(t *testing.T, fault Fault) *Server {
	t.Helper()

	return start(t, &Server{fault: fault, always: true})
}

func start(t *testing.T, s *Server) *Server {
	t.Helper()
	s.srv = httptest.NewUnstartedServer(http.NotFoundHandler())
	s.srv.TLS = &tls.Config{NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS12}
	s.srv.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
		"h2": func(_ *http.Server, conn *tls.Conn, _ http.Handler) { s.serve(conn) },
	}
	s.srv.StartTLS()
	s.URL = s.srv.URL
	t.Cleanup(s.srv.Close)

	return s
}

// Client returns a new client that speaks HTTP/2 to the server.
func (s *Server) Client(t *testing.T) *http.Client {
	t.Helper()
	base, ok := s.srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("the test server's client has no *http.Transport")
	}
	tr := &http.Transport{TLSClientConfig: base.TLSClientConfig.Clone(), ForceAttemptHTTP2: true}
	t.Cleanup(tr.CloseIdleConnections)

	return &http.Client{Transport: tr, Timeout: connTimeout}
}

// Bodies returns the body of each request the server has read, in order.
func (s *Server) Bodies() []string {
	var bodies []string
	for _, r := range s.Requests() {
		bodies = append(bodies, r.Body)
	}

	return bodies
}

// Requests returns each request the server has read, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]Request(nil), s.requests...)
}

// record stores a request and reports whether the fault applies to it.
func (s *Server) record(r Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r)

	return s.always || len(s.requests) == 1
}

// serve handles one connection until the client closes it, the deadline
// passes or a write fails; the test sees any of these as its own error.
func (s *Server) serve(conn *tls.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(connTimeout))
	r := bufio.NewReader(conn)
	if _, err := io.ReadFull(r, make([]byte, prefaceLen)); err != nil {
		return
	}
	if writeFrame(conn, frameSettings, 0, 0, nil) != nil {
		return
	}
	if s.fault == CloseBeforeRequest {
		return
	}
	requests := map[uint32]Request{}
	for {
		var head [9]byte
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return
		}
		payload := make([]byte, int(head[0])<<16|int(head[1])<<8|int(head[2]))
		if _, err := io.ReadFull(r, payload); err != nil {
			return
		}
		kind, flags, stream := head[3], head[4], binary.BigEndian.Uint32(head[5:])
		switch kind {
		case frameSettings:
			if flags&flagAck == 0 && writeFrame(conn, frameSettings, flagAck, 0, nil) != nil {
				return
			}
		case frameData, frameHeaders:
			req := requests[stream]
			if kind == frameData {
				req.Body += string(payload)
			} else {
				req.EndsWithHeaders = flags&flagEndStream != 0
				req.ZeroLength = bytes.Contains(payload, zeroLength)
			}
			requests[stream] = req
			if flags&flagEndStream != 0 && s.answer(conn, stream, req) != nil {
				return
			}
		}
	}
}

func (s *Server) answer(w io.Writer, stream uint32, req Request) error {
	if !s.record(req) {
		if err := writeFrame(w, frameHeaders, flagEndHeaders, stream, []byte{status200}); err != nil {
			return err
		}

		return writeFrame(w, frameData, flagEndStream, stream, []byte("{}"))
	}
	switch s.fault {
	case InformationalThenRefused:
		if err := writeFrame(w, frameHeaders, flagEndHeaders, stream, status103); err != nil {
			return err
		}

		return writeFrame(w, frameRSTStream, 0, stream, binary.BigEndian.AppendUint32(nil, codeRefusedStream))
	case ResetRefusedStream:
		return writeFrame(w, frameRSTStream, 0, stream, binary.BigEndian.AppendUint32(nil, codeRefusedStream))
	case GoAway:
		// Last stream 0 and NO_ERROR, 4 bytes each.
		return writeFrame(w, frameGoAway, 0, 0, make([]byte, 8))
	case CloseAfterRequest:
		return errClose
	case ResetInternalError:
		return writeFrame(w, frameRSTStream, 0, stream, binary.BigEndian.AppendUint32(nil, codeInternalError))
	case ResetCancel:
		return writeFrame(w, frameRSTStream, 0, stream, binary.BigEndian.AppendUint32(nil, codeCancel))
	default:
		return writeFrame(w, frameRSTStream, 0, stream, binary.BigEndian.AppendUint32(nil, codeProtocolError))
	}
}

func writeFrame(w io.Writer, kind, flags byte, stream uint32, payload []byte) error {
	n := len(payload)
	frame := []byte{byte(n >> 16), byte(n >> 8), byte(n), kind, flags}
	frame = binary.BigEndian.AppendUint32(frame, stream)
	_, err := w.Write(append(frame, payload...))

	return err
}
