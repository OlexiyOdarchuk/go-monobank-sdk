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
	if timeout > 0 {
		ctl := http.NewResponseController(w)
		if err := ctl.SetReadDeadline(time.Now().Add(timeout)); err == nil {
			// The server may already be waiting for another request. Leaving
			// this deadline in place could cancel the current handler's context.
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
			// On a timeout keep the expired deadline until net/http closes
			// the stream. Otherwise its attempt to drain the unread bytes
			// can block the 408 response indefinitely.
			if Status(err) != http.StatusRequestTimeout {
				_ = ctl.SetReadDeadline(time.Time{})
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
