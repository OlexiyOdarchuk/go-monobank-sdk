//go:build darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd

package relay

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What flock answers on file systems that the tests do not have.
func TestFlockErrors(t *testing.T) {
	for name, tt := range map[string]struct {
		errno    syscall.Errno
		readOnly bool // the user may only read the lock file
		wait     time.Duration
		inUse    bool // else the error is a warning
	}{
		"held":                    {errno: syscall.EWOULDBLOCK, wait: 30 * time.Second, inUse: true},
		"held, SMB":               {errno: syscall.EACCES, wait: 30 * time.Second, inUse: true},
		"NFS, only read":          {errno: syscall.EBADF, readOnly: true, inUse: true},
		"writable, EBADF":         {errno: syscall.EBADF},
		"no locks":                {errno: syscall.ENOLCK},
		"no locks, only read":     {errno: syscall.ENOLCK, readOnly: true},
		"not supported":           {errno: syscall.EOPNOTSUPP},
		"held, SMB and only read": {errno: syscall.EACCES, readOnly: true, wait: 30 * time.Second, inUse: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "relay.json.lock")
			require.NoError(t, os.WriteFile(path, nil, 0o600))
			synctest.Test(t, func(t *testing.T) {
				l := stateLocker{
					open: func(path string, flag int, perm os.FileMode) (*os.File, error) {
						if tt.readOnly && flag != os.O_RDONLY {
							return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}
						}

						return os.OpenFile(path, flag, perm)
					},
					try: func(*os.File) error { return os.NewSyscallError("flock", tt.errno) },
				}
				start := time.Now()
				f, err := l.take(path)
				assert.Nil(t, f)
				assert.Equal(t, tt.wait, time.Since(start))
				if !tt.inUse {
					require.ErrorIs(t, err, tt.errno)
					require.NotErrorIs(t, err, ErrStateFileInUse)

					return
				}
				require.ErrorIs(t, err, ErrStateFileInUse)
				assert.Contains(t, err.Error(), strconv.Quote(path))
				if tt.wait == 0 {
					require.ErrorIs(t, err, fs.ErrPermission)
				}
			})
		})
	}
}
