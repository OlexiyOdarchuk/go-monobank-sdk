//go:build darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd

package relay

import (
	"errors"
	"os"
	"syscall"
)

// canLock: the system has flock. Its lock belongs to the open file, so two
// relays of one process exclude each other too, and ends with the process.
// os.OpenFile opens with O_CLOEXEC, so no program started later has it.
const canLock = true

func tryLock(f *os.File) error { return flock(f, syscall.LOCK_EX|syscall.LOCK_NB) }

func unlock(f *os.File) { _ = flock(f, syscall.LOCK_UN) }

func flock(f *os.File, how int) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno error
	err = conn.Control(func(fd uintptr) {
		for {
			errno = syscall.Flock(int(fd), how)
			if !errors.Is(errno, syscall.EINTR) {
				return
			}
		}
	})
	switch {
	case err != nil:
		return err
	case errors.Is(errno, syscall.EWOULDBLOCK):
		return errLockHeld
	}

	return os.NewSyscallError("flock", errno)
}

// isHeld is about opening the file, which a lock does not prevent here.
func isHeld(error) bool { return false }
