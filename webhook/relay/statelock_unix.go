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
	if err != nil {
		return err
	}

	return os.NewSyscallError("flock", errno)
}

// isLocked reports whether err of tryLock says that somebody has the lock.
// The SMB client of Linux answers EACCES for that.
func isLocked(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EACCES)
}

// needsWriting reports whether err of tryLock says that the file has to be
// open for writing, as NFS wants for an exclusive lock.
func needsWriting(err error) bool { return errors.Is(err, syscall.EBADF) }

// noLocks reports whether err of tryLock says that the system or the file
// system has no locks.
func noLocks(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.ENOLCK)
}

// isReadOnly reports whether err of opening a file says that its file system
// takes no changes.
func isReadOnly(err error) bool { return errors.Is(err, syscall.EROFS) }

// isHeld is about opening the file, which a lock does not prevent here.
func isHeld(error) bool { return false }
