//go:build darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd

package relay

import (
	"errors"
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
		inUse    bool
		warns    bool // with neither New fails: it is not known who has the file
	}{
		"held":                    {errno: syscall.EWOULDBLOCK, wait: 30 * time.Second, inUse: true},
		"held, SMB":               {errno: syscall.EACCES, wait: 30 * time.Second, inUse: true},
		"NFS, only read":          {errno: syscall.EBADF, readOnly: true, inUse: true},
		"writable, EBADF":         {errno: syscall.EBADF},
		"I/O error":               {errno: syscall.EIO},
		"I/O error, only read":    {errno: syscall.EIO, readOnly: true},
		"invalid":                 {errno: syscall.EINVAL},
		"not permitted":           {errno: syscall.EPERM},
		"no locks":                {errno: syscall.ENOLCK, warns: true},
		"no locks, only read":     {errno: syscall.ENOLCK, readOnly: true, warns: true},
		"not supported":           {errno: syscall.EOPNOTSUPP, warns: true},
		"no such call":            {errno: syscall.ENOSYS, warns: true},
		"held, SMB and only read": {errno: syscall.EACCES, readOnly: true, wait: 30 * time.Second, inUse: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "relay.json.lock")
			require.NoError(t, os.WriteFile(path, nil, 0o600))
			synctest.Test(t, func(t *testing.T) {
				var opened []*os.File
				l := stateLocker{
					open: func(path string, flag int, perm os.FileMode) (*os.File, error) {
						if tt.readOnly && flag != os.O_RDONLY {
							return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}
						}

						f, err := os.OpenFile(path, flag, perm)
						if err == nil {
							opened = append(opened, f)
						}

						return f, err
					},
					try: func(*os.File) error { return os.NewSyscallError("flock", tt.errno) },
				}
				start := time.Now()
				f, err := l.take(path)
				assert.Nil(t, f)
				assert.Equal(t, tt.wait, time.Since(start))
				assert.NotEmpty(t, opened)
				for _, f := range opened {
					require.ErrorIs(t, f.Close(), os.ErrClosed)
				}
				_, warns := errors.AsType[*noLockError](err)
				assert.Equal(t, tt.warns, warns, "%v", err)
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

// What the system answers when the lock file is opened or created. Only where
// there is none and this user may not make one does New go on without a lock.
func TestLockFileOpenErrors(t *testing.T) {
	const create = os.O_RDWR | os.O_CREATE
	type errnos = map[int]syscall.Errno
	for name, tt := range map[string]struct {
		there bool
		errs  errnos        // by the flags of the call; any other works
		want  syscall.Errno // 0: the lock is taken
		warns bool
	}{
		"no permission to create":        {errs: errnos{create: syscall.EACCES}, want: syscall.EACCES, warns: true},
		"creating is not permitted":      {errs: errnos{create: syscall.EPERM}, want: syscall.EPERM, warns: true},
		"read-only file system":          {errs: errnos{create: syscall.EROFS}, want: syscall.EROFS, warns: true},
		"full disk":                      {errs: errnos{create: syscall.ENOSPC}, want: syscall.ENOSPC},
		"too many files, to create":      {errs: errnos{create: syscall.EMFILE}, want: syscall.EMFILE},
		"I/O error, to create":           {errs: errnos{create: syscall.EIO}, want: syscall.EIO},
		"too many files":                 {there: true, errs: errnos{os.O_RDWR: syscall.EMFILE}, want: syscall.EMFILE},
		"too many files of the system":   {there: true, errs: errnos{os.O_RDWR: syscall.ENFILE}, want: syscall.ENFILE},
		"I/O error":                      {there: true, errs: errnos{os.O_RDWR: syscall.EIO}, want: syscall.EIO},
		"denied, then too many files":    {there: true, errs: errnos{os.O_RDWR: syscall.EACCES, os.O_WRONLY: syscall.EMFILE}, want: syscall.EMFILE},
		"there, on a read-only system":   {there: true, errs: errnos{os.O_RDWR: syscall.EROFS, os.O_WRONLY: syscall.EROFS}},
		"there, and only read permitted": {there: true, errs: errnos{os.O_RDWR: syscall.EACCES, os.O_WRONLY: syscall.EACCES}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "relay.json.lock")
			if tt.there {
				require.NoError(t, os.WriteFile(path, nil, 0o600))
			}
			l := stateLocker{try: func(*os.File) error { return nil }, open: func(path string, flag int, perm os.FileMode) (*os.File, error) {
				if errno, fails := tt.errs[flag]; fails {
					return nil, &fs.PathError{Op: "open", Path: path, Err: errno}
				}

				return os.OpenFile(path, flag, perm)
			}}
			f, err := l.take(path)
			if tt.want == 0 {
				require.NoError(t, err)
				require.NoError(t, f.Close())

				return
			}
			assert.Nil(t, f)
			require.ErrorIs(t, err, tt.want)
			require.NotErrorIs(t, err, ErrStateFileInUse)
			_, warns := errors.AsType[*noLockError](err)
			assert.Equal(t, tt.warns, warns, "%v", err)
			if !warns {
				assert.Contains(t, err.Error(), strconv.Quote(path))
			}
		})
	}
}

// A directory can be opened for reading, and flock takes it.
func TestLockFileThatIsADirectoryNotToBeWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json.lock")
	require.NoError(t, os.Mkdir(path, 0o700))
	var opened *os.File
	l := stateLocker{try: tryLock, open: func(path string, flag int, perm os.FileMode) (*os.File, error) {
		if flag != os.O_RDONLY {
			return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}
		}
		var err error
		opened, err = os.OpenFile(path, flag, perm)

		return opened, err
	}}
	f, err := l.take(path)
	assert.Nil(t, f)
	require.ErrorIs(t, err, errDirectory)
	require.NotErrorIs(t, err, ErrStateFileInUse)
	_, warns := errors.AsType[*noLockError](err)
	assert.False(t, warns)
	require.ErrorIs(t, opened.Close(), os.ErrClosed)
}
