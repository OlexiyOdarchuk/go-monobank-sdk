package relay

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// ErrStateFileInUse indicates that [New] could not have
// [APIOptions.StateFile] for itself: another process, or another relay of
// this one, still had it after 30 s; or the lock file beside it exists and
// may not be opened, so whether anybody has the state file is unknown. The
// second also matches [fs.ErrPermission], and another attempt does not help
// until the permissions are changed. The error names the lock file.
var ErrStateFileInUse = errors.New("relay: the state file is in use, or may be")

const (
	// lockWait is how long New waits for the state file. The same in
	// monobank-rs.
	lockWait = 30 * time.Second
	// lockRetry is the pause between two attempts.
	lockRetry = 100 * time.Millisecond
)

// errLockHeld is the only answer of the system that is waited out: somebody
// else has the lock.
var errLockHeld = errors.New("locked by another process")

// stateLocker takes the lock of a state file with the system's calls, which
// tests replace.
type stateLocker struct {
	open func(path string, flag int, perm os.FileMode) (*os.File, error)
	try  func(*os.File) error // the system's own error: see isLocked
}

// lockFile is the open lock file.
type lockFile struct {
	*os.File
	// readOnly is why it could not be opened for writing; nil if it was.
	readOnly error
}

// lockStateFile takes the lock on the file beside the state file at path
// and waits up to lockWait for it. The state file itself cannot carry it: a
// save replaces that file. The path is not cleaned, so that the system finds
// the directory as it does for the rename of a save.
//
// An error with ErrStateFileInUse stops New; any other one means that no
// lock can be had here.
func lockStateFile(path string) (*os.File, error) {
	if !canLock {
		return nil, errors.ErrUnsupported
	}
	l := stateLocker{open: os.OpenFile, try: tryLock}

	return l.take(path + ".lock")
}

// take polls: a call that waits in the system could not be given up.
func (l *stateLocker) take(path string) (*os.File, error) {
	deadline := time.Now().Add(lockWait)
	for {
		f, err := l.attempt(path)
		if !errors.Is(err, errLockHeld) {
			return f, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, fmt.Errorf("%w: %q is still locked after %s", ErrStateFileInUse, path, lockWait)
		}
		time.Sleep(min(lockRetry, left))
	}
}

func (l *stateLocker) attempt(path string) (*os.File, error) {
	f, err := l.openOrCreate(path)
	if err != nil {
		return nil, err
	}
	err = l.try(f.File)
	if err == nil {
		return f.File, nil
	}
	_ = f.Close()
	switch {
	case isLocked(err):
		return nil, errLockHeld
	case f.readOnly != nil && needsWriting(err):
		return nil, fmt.Errorf("%w: %q cannot be opened for writing, which its file system needs for a lock: %w",
			ErrStateFileInUse, path, withoutPath(f.readOnly))
	}

	return nil, err
}

// openOrCreate opens the lock file, or creates it when there is none. If
// that fails it looks again: another process may have created it meanwhile,
// and then that file decides.
func (l *stateLocker) openOrCreate(path string) (*lockFile, error) {
	f, err := l.openExisting(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return f, err
	}
	created, createErr := l.open(path, os.O_RDWR|os.O_CREATE, 0o600)
	if createErr == nil {
		return &lockFile{File: created}, nil
	}
	f, err = l.openExisting(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, createErr
	}

	return f, err
}

// openExisting opens the lock file in any mode the user may: each is enough
// for a lock on a local disk. A lock over NFS needs writing, so reading only
// is the last.
func (l *stateLocker) openExisting(path string) (*lockFile, error) {
	var denied, last error
	for _, flag := range []int{os.O_RDWR, os.O_WRONLY, os.O_RDONLY} {
		f, err := l.open(path, flag, 0)
		switch {
		case err == nil && flag == os.O_RDONLY:
			return &lockFile{File: f, readOnly: last}, nil
		case err == nil:
			return &lockFile{File: f}, nil
		case errors.Is(err, fs.ErrNotExist):
			return nil, err
		case isHeld(err):
			return nil, errLockHeld
		case errors.Is(err, fs.ErrPermission):
			denied = err
		}
		last = err
	}
	if denied == nil {
		return nil, last
	}
	// Denied for the file, or for its directory, where nothing says that
	// there is one.
	if _, err := os.Lstat(path); err != nil {
		return nil, err
	}

	return nil, fmt.Errorf("%w: %q exists and cannot be opened: %w", ErrStateFileInUse, path, withoutPath(denied))
}

// withoutPath is the cause of a file error without the path.
func withoutPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}

	return err
}

// releaseStateFile gives up the lock; nil is no lock. The file stays: a
// process may have it open and wait for its lock, and after a removal the
// next one would lock another file.
func releaseStateFile(f *os.File) {
	if f == nil {
		return
	}
	// Not left to Close alone: a child between fork and exec still has the
	// file open, and Windows may take its time.
	unlock(f)
	_ = f.Close()
}
