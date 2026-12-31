//go:build !(darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || windows)

package relay

import (
	"errors"
	"os"
)

// canLock: package syscall has no lock here that ends with the process and
// is one of the open file.
const canLock = false

func tryLock(*os.File) error { return errors.ErrUnsupported }

func unlock(*os.File) {}

func isLocked(error) bool { return false }

func needsWriting(error) bool { return false }

func noLocks(error) bool { return false }

func isReadOnly(error) bool { return false }

func isHeld(error) bool { return false }
