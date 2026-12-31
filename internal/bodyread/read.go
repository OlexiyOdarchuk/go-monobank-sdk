// Package bodyread bounds a handler's request body by size and time.
package bodyread

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// defaultTimeout is the limit when the application sets none.
const defaultTimeout = 10 * time.Second

// emptyWait is how long at most [Body.Empty] waits for a chunked body to end or to
// begin. An empty one ends in the packet of the headers or right after it.
const emptyWait = time.Second

// Body is the body of one request, with its limits already in force.
type Body struct {
	w          http.ResponseWriter
	r          *http.Request
	ctl        *http.ResponseController
	limited    bool          // this package set the read deadline
	until      time.Time     // the end of the application's own limit, if any
	server     time.Duration // ReadTimeout of the server, if any
	closing    bool          // this package set Connection
	connection []string      // Connection before that
}

// Begin sets the limits of r's body: call it before the first answer.
// timeout is for the whole body, counted from here: 0 means defaultTimeout,
// a negative one no limit of its own. Where the deadline cannot be set, such
// as behind a ResponseWriter without Unwrap, only the server's own timeouts
// apply.
//
// Until [Body.Read] or [Body.Empty] has met the end of the body, an answer closes an
// HTTP/1 connection. Over HTTP/2 only the stream ends, and a Connection
// header would close the connection the other requests use.
func Begin(w http.ResponseWriter, r *http.Request, timeout time.Duration) *Body {
	b := &Body{w: w, r: r, ctl: http.NewResponseController(w)}
	if r.ContentLength == 0 || r.Body == nil || r.Body == http.NoBody {
		// A deadline would end the request's context while the handler works.
		return b
	}
	if timeout == 0 {
		timeout = defaultTimeout
	}
	// SetReadDeadline replaces the server deadline. Preserve a shorter
	// or equal server timeout, which may already include header read time.
	if srv, _ := r.Context().Value(http.ServerContextKey).(*http.Server); srv != nil {
		b.server = srv.ReadTimeout
	}
	if timeout > 0 && (b.server <= 0 || b.server > timeout) {
		b.until = time.Now().Add(timeout)
		// An error is no reason to refuse the request.
		b.limited = b.ctl.SetReadDeadline(b.until) == nil
	}
	if r.ProtoMajor == 1 {
		b.closing, b.connection = true, w.Header()["Connection"]
		w.Header().Set("Connection", "close")
	}

	return b
}

// Read reads the body, at most maxBytes of it. A Content-Length over
// maxBytes is an *http.MaxBytesError without reading anything. The text of
// another error does not quote the request.
func (b *Body) Read(maxBytes int64) ([]byte, error) {
	if b.r.ContentLength > maxBytes {
		return nil, &http.MaxBytesError{Limit: maxBytes}
	}
	data, err := io.ReadAll(http.MaxBytesReader(b.w, b.r.Body, maxBytes))
	if err != nil {
		// The deadline and Connection stay.
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return data, err
		}

		return data, &readError{err}
	}
	b.finish()

	return data, nil
}

// Empty reports whether the request has no body, for a handler that refuses it
// for its headers unless it has none. A body with a Content-Length is not
// touched. Of another one at most a byte is read, within a second, or within a
// shorter limit of the application or the server: a body that neither ends nor
// begins by then, or breaks off, is not empty. Where the deadline cannot be
// set, only the server's own timeouts bound the wait. After false
// the body is not to be read, and an answer closes an HTTP/1 connection.
func (b *Body) Empty() bool {
	switch {
	case b.r.ContentLength == 0 || b.r.Body == nil || b.r.Body == http.NoBody:
		return true
	case b.r.ContentLength > 0:
		return false
	}
	// A shorter limit is in force already; this one must not extend it.
	end := time.Now().Add(emptyWait)
	shorter := !b.until.IsZero() && !b.until.After(end) || b.server > 0 && b.server <= emptyWait
	if !shorter && b.ctl.SetReadDeadline(end) == nil {
		b.limited = true
	}
	if _, err := io.ReadFull(b.r.Body, make([]byte, 1)); !errors.Is(err, io.EOF) {
		return false
	}
	b.finish()

	return true
}

// finish undoes what Begin set, once the body was read to its end.
func (b *Body) finish() {
	if b.limited {
		// The server may already be waiting for another request. Leaving
		// this deadline in place could cancel the current handler's
		// context.
		_ = b.ctl.SetReadDeadline(time.Time{})
	}
	if b.closing {
		delete(b.w.Header(), "Connection")
		if b.connection != nil {
			b.w.Header()["Connection"] = b.connection
		}
	}
}

// Read is [Begin] and [Body.Read] for a handler that reads the body first.
func Read(w http.ResponseWriter, r *http.Request, maxBytes int64, timeout time.Duration) ([]byte, error) {
	return Begin(w, r, timeout).Read(maxBytes)
}

// readError hides the text of a failed read, in which net/http can quote a
// part of the request, and keeps the cause for errors.Is and errors.As.
type readError struct{ cause error }

func (*readError) Error() string { return "the body did not arrive whole" }

func (e *readError) Unwrap() error { return e.cause }

// Format prints the text of Error for every verb: %#v and %d would show the
// cause.
func (e *readError) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, e.Error()) }

// Status distinguishes a read deadline from another body read failure, for
// the relay's API. The receivers of the bank's requests answer 408 to both.
func Status(err error) int {
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return http.StatusRequestTimeout
	}

	return http.StatusBadRequest
}
