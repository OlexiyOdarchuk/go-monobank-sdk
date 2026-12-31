package relay

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tree lists everything under root with its mode.
func tree(t *testing.T, root string) map[string]fs.FileMode {
	t.Helper()
	all := make(map[string]fs.FileMode)
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil {
			all[path] = d.Type()
		}

		return err
	}))

	return all
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
}

// Also on a system without locks: New looks for the directory itself.
func TestStateFileWithoutItsDirectory(t *testing.T) {
	inRoot := func(names ...string) func(*testing.T, string) string {
		return func(_ *testing.T, root string) string {
			return filepath.Join(append([]string{root}, names...)...)
		}
	}
	for name, tt := range map[string]struct {
		path   func(t *testing.T, root string) string
		notDir bool // a part of the path is something else
	}{
		"missing":        {path: inRoot("missing", "relay.json")},
		"missing parent": {path: inRoot("missing", "state", "relay.json")},
		"relative": {path: func(t *testing.T, root string) string {
			t.Helper()
			t.Chdir(root)

			return filepath.Join("missing", "relay.json")
		}},
		"file": {path: inRoot("file", "relay.json"), notDir: true},
		"file, forward slashes": {notDir: true, path: func(_ *testing.T, root string) string {
			return filepath.ToSlash(filepath.Join(root, "file")) + "/relay.json"
		}},
		"parent file": {path: inRoot("file", "state", "relay.json"), notDir: runtime.GOOS != "windows"},
		"dangling link": {path: func(t *testing.T, root string) string {
			t.Helper()
			symlink(t, filepath.Join(root, "missing"), filepath.Join(root, "link"))

			return filepath.Join(root, "link", "relay.json")
		}},
		"link to a file": {notDir: true, path: func(t *testing.T, root string) string {
			t.Helper()
			symlink(t, filepath.Join(root, "file"), filepath.Join(root, "link"))

			return filepath.Join(root, "link", "relay.json")
		}},
		"missing before ..": {path: func(t *testing.T, root string) string {
			t.Helper()
			if runtime.GOOS == "windows" {
				t.Skip("the system takes .. off first")
			}

			return root + "/missing/../relay.json" // the rename of a save would fail
		}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "file"), nil, 0o600))
			path := tt.path(t, root)
			before := tree(t, root)

			var errs []error
			r, err := stateRelay(t, path, &errs)
			assert.Nil(t, r)
			require.ErrorIs(t, err, fs.ErrNotExist)
			require.ErrorIs(t, err, errState)
			require.NotErrorIs(t, err, ErrStateFileInUse)
			assert.Contains(t, err.Error(), "directory does not exist")
			if tt.notDir {
				assert.Contains(t, err.Error(), "is not a directory")
			}
			assert.NotContains(t, err.Error(), root)
			assert.Empty(t, errs)
			assert.Equal(t, before, tree(t, root), "nothing is created")
		})
	}
}

func TestStateFileInALinkedDirectory(t *testing.T) {
	skipWithoutLocks(t)
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "real"), 0o700))
	symlink(t, filepath.Join(root, "real"), filepath.Join(root, "link"))
	var errs []error
	r, err := stateRelay(t, filepath.Join(root, "link", "relay.json"), &errs)
	require.NoError(t, err)
	defer crash(r)
	assert.Empty(t, errs)
	assert.FileExists(t, filepath.Join(root, "real", "relay.json.lock"))
}

func TestDirectoryOfAStateFileInTheRoot(t *testing.T) {
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	assert.NoError(t, checkDirectory(root+"relay.json"))
	assert.NoError(t, checkDirectory(filepath.ToSlash(root)+"relay.json"))
}

// A directory that cannot be looked at may exist, so the error is the
// system's own.
func TestStateFileBehindADeniedDirectory(t *testing.T) {
	skipAsRoot(t)
	denied := filepath.Join(t.TempDir(), "denied")
	require.NoError(t, os.Mkdir(denied, 0))
	t.Cleanup(func() { _ = os.Chmod(denied, 0o700) })
	_, err := stateRelay(t, filepath.Join(denied, "state", "relay.json"), nil)
	require.ErrorIs(t, err, fs.ErrPermission)
	assert.NotErrorIs(t, err, fs.ErrNotExist)
}

// A lock file that leads nowhere may be made later, as the directory of a state
// file may: a relay without a lock would not keep out the next one then (#718).
func TestLockFileThatLeadsNowhere(t *testing.T) {
	skipWithoutLocks(t)
	root := t.TempDir()
	path := filepath.Join(root, "relay.json")
	symlink(t, filepath.Join(root, "missing", "lock"), path+".lock")
	var errs []error
	_, err := stateRelay(t, path, &errs)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NotErrorIs(t, err, ErrStateFileInUse)
	assert.Contains(t, err.Error(), strconv.Quote(path+".lock"))
	assert.Empty(t, errs)
}
