//go:build !plan9

package relay

import (
	"errors"
	"syscall"
)

// errnoText returns the system's own text of the error number in err, "" if
// there is none.
func errnoText(err error) string {
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return errno.Error()
	}

	return ""
}
