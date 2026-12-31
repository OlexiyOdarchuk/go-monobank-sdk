package relay

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// canLock: the system has LockFileEx. Its lock belongs to the handle, so two
// relays of one process exclude each other too, and ends with the process.
// Handles of os.OpenFile are not inherited.
const canLock = true

const (
	lockfileFailImmediately = 1
	lockfileExclusiveLock   = 2

	errorInvalidFunction  syscall.Errno = 1
	errorWriteProtect     syscall.Errno = 19
	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

const allBytes = 0xffffffff // each half of the length of the locked range

func tryLock(f *os.File) error {
	return withHandle(f, func(h uintptr) error {
		ok, _, err := procLockFileEx.Call(h, lockfileExclusiveLock|lockfileFailImmediately, 0, allBytes, allBytes,
			uintptr(unsafe.Pointer(new(syscall.Overlapped))))
		if ok != 0 {
			return nil
		}

		return os.NewSyscallError("LockFileEx", err)
	})
}

// isLocked reports whether err of tryLock says that somebody has the lock.
func isLocked(err error) bool {
	return errors.Is(err, errorLockViolation) || errors.Is(err, syscall.ERROR_IO_PENDING)
}

// noLocks reports whether err of tryLock says that the system or the file
// system has no locks.
func noLocks(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, errorInvalidFunction)
}

// isReadOnly reports whether err of opening a file says that its disk takes no
// changes.
func isReadOnly(err error) bool { return errors.Is(err, errorWriteProtect) }

// needsWriting: a handle for reading is enough here.
func needsWriting(error) bool { return false }

func unlock(f *os.File) {
	_ = withHandle(f, func(h uintptr) error {
		_, _, _ = procUnlockFileEx.Call(h, 0, allBytes, allBytes, uintptr(unsafe.Pointer(new(syscall.Overlapped))))

		return nil
	})
}

func withHandle(f *os.File, do func(uintptr) error) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var result error
	if err := conn.Control(func(h uintptr) { result = do(h) }); err != nil {
		return err
	}

	return result
}

// isHeld reports whether the lock file could not be opened because somebody
// has it open and shares it with nobody.
func isHeld(err error) bool { return errors.Is(err, errorSharingViolation) }
