// Package bodyread bounds a handler's request body by size and time.
package bodyread

import (
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// Read applies one deadline to the entire body. A middleware wrapper
// without Unwrap may hide the server's deadline support.
func Read(w http.ResponseWriter, r *http.Request, maxBytes int64, timeout time.Duration) ([]byte, error) {
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	// SetReadDeadline replaces the server deadline. Preserve a shorter
	// or equal server timeout, which may already include header read time.
	srv, _ := r.Context().Value(http.ServerContextKey).(*http.Server)
	if timeout > 0 && (srv == nil || srv.ReadTimeout <= 0 || srv.ReadTimeout > timeout) {
		ctl := http.NewResponseController(w)
		if err := ctl.SetReadDeadline(time.Now().Add(timeout)); err == nil {
			// The server may already be waiting for another request. Leaving
			// this deadline in place could cancel the current handler's context.
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
			// Only a complete read makes it safe to remove the deadline.
			// On failure net/http may drain the rest before sending the error.
			if err == nil {
				_ = ctl.SetReadDeadline(time.Time{})
			} else if _, large := errors.AsType[*http.MaxBytesError](err); large && r.ProtoMajor == 1 {
				// A wrapper hides MaxBytesReader's private signal to the
				// server. Do not wait for more input to reuse this connection.
				w.Header().Set("Connection", "close")
			}
			return b, err
		} else if !errors.Is(err, http.ErrNotSupported) {
			return nil, err
		}
	}
	return io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
}

// Status distinguishes a read deadline from another body read failure.
func Status(err error) int {
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return http.StatusRequestTimeout
	}
	return http.StatusBadRequest
}
