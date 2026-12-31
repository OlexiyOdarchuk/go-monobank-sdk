package relay

import (
	"io/fs"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
)

// CI has no Windows. The numbers are those of winerror.h.
func TestLockErrorsOfWindows(t *testing.T) {
	for errno, want := range map[syscall.Errno]struct{ none, readOnly, held, locked bool }{
		1:   {none: true},     // ERROR_INVALID_FUNCTION
		50:  {none: true},     // ERROR_NOT_SUPPORTED
		19:  {readOnly: true}, // ERROR_WRITE_PROTECT
		32:  {held: true},     // ERROR_SHARING_VIOLATION
		33:  {locked: true},   // ERROR_LOCK_VIOLATION
		4:   {},               // ERROR_TOO_MANY_OPEN_FILES
		87:  {},               // ERROR_INVALID_PARAMETER
		112: {},               // ERROR_DISK_FULL
	} {
		call := os.NewSyscallError("LockFileEx", errno)
		open := &fs.PathError{Op: "open", Path: "x", Err: errno}
		assert.Equal(t, want.none, noLocks(call), "%d", errno)
		assert.Equal(t, want.locked, isLocked(call), "%d", errno)
		assert.Equal(t, want.readOnly, isReadOnly(open), "%d", errno)
		assert.Equal(t, want.held, isHeld(open), "%d", errno)
	}
}
