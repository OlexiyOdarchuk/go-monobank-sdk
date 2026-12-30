// Package bodyread bounds a handler's request body by size and time.
package bodyread

import (
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// defaultTimeout is the limit when the application sets none.
const defaultTimeout = 10 * time.Second

// Read reads the body of r, at most maxBytes of it, within timeout: 0 means
// defaultTimeout, a negative one no limit of its own. Where the deadline
// cannot be set, such as behind a ResponseWriter without Unwrap, only the
// server's own timeouts apply.
func Read(w http.ResponseWriter, r *http.Request, maxBytes int64, timeout time.Duration) ([]byte, error) {
	if timeout == 0 {
		timeout = defaultTimeout
	}
	ctl := http.NewResponseController(w)
	limited := false
	// SetReadDeadline replaces the server deadline. Preserve a shorter
	// or equal server timeout, which may already include header read time.
	srv, _ := r.Context().Value(http.ServerContextKey).(*http.Server)
	if timeout > 0 && (srv == nil || srv.ReadTimeout <= 0 || srv.ReadTimeout > timeout) {
		// An error is no reason to refuse the request.
		limited = ctl.SetReadDeadline(time.Now().Add(timeout)) == nil
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	if err == nil {
		if limited {
			// The server may already be waiting for another request. Leaving
			// this deadline in place could cancel the current handler's
			// context. After an error it stays: net/http may read the rest of
			// the body before it sends the answer.
			_ = ctl.SetReadDeadline(time.Time{})
		}

		return b, nil
	}
	if _, large := errors.AsType[*http.MaxBytesError](err); large && r.ProtoMajor == 1 {
		// A wrapper hides MaxBytesReader's private signal to the
		// server. Do not wait for more input to reuse this connection.
		w.Header().Set("Connection", "close")
	}

	return b, err
}

// Status distinguishes a read deadline from another body read failure.
func Status(err error) int {
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return http.StatusRequestTimeout
	}

	return http.StatusBadRequest
}
