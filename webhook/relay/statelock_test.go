package relay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// crash gives up r's lock of the state file as the end of its process would:
// nothing else of r is stopped.
func crash(r *Relay) { r.api.endChanges() }

func skipWithoutLocks(t *testing.T) {
	t.Helper()
	if !canLock {
		t.Skip("the SDK has no file lock on " + runtime.GOOS)
	}
}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() <= 0 { // -1 on Windows, where a mode does not deny either
		t.Skip("file modes do not keep this user out")
	}
}

// requireInUse checks that nobody can have the state file at path now, and
// that New gives up after exactly 30 s. It runs in a synctest bubble, so
// the 30 s take no time, also when another process has the lock.
func requireInUse(t *testing.T, path string) {
	t.Helper()
	start := time.Now()
	_, err := stateRelay(t, path, nil)
	require.ErrorIs(t, err, ErrStateFileInUse)
	if !filepath.IsAbs(path) {
		dir, err := os.Getwd()
		require.NoError(t, err)
		path = dir + string(filepath.Separator) + path
		if runtime.GOOS == "windows" { // where the system cleans it too
			path = filepath.Clean(path)
		}
	}
	assert.Contains(t, err.Error(), strconv.Quote(path+".lock"))
	assert.Equal(t, 30*time.Second, time.Since(start))
}

// requireFree checks that New has the state file at once, and leaves it free.
func requireFree(t *testing.T, path string) {
	t.Helper()
	start := time.Now()
	r, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	assert.Zero(t, time.Since(start))
	crash(r)
}

func keyNames(t *testing.T, r *Relay) []string {
	t.Helper()
	keys, err := r.Keys()
	require.NoError(t, err)
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = k.Name
	}

	return names
}

// --- Other processes ---

const (
	lockChildPath = "RELAY_LOCK_TEST_STATE"
	lockChildOnce = "RELAY_LOCK_TEST_ONCE"
	childSays     = "@@ "
)

// TestStateLockChild is the other process of the tests below.
func TestStateLockChild(t *testing.T) {
	path := os.Getenv(lockChildPath)
	if path == "" {
		t.Skip("run by the tests of the lock")
	}
	say := func(s string) { fmt.Println(childSays + s) }
	if path == "none" { // a child of a process that has the lock
		say("started")
		_, _ = io.Copy(io.Discard, os.Stdin)

		return
	}
	r, err := stateRelay(t, path, nil)
	if err != nil {
		say(err.Error())

		return
	}
	if name := os.Getenv(lockChildOnce); name != "" {
		say(lockedTurn(r, path, name))

		return
	}
	say("started")
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if in.Text() == "shutdown" {
			err = r.Shutdown(context.Background())
		} else {
			_, err = r.IssueKey(context.Background(), KeyRequest{Name: in.Text()})
		}
		say(fmt.Sprint("done ", err))
	}
}

// lockedTurn does what only the one process with the lock may do.
func lockedTurn(r *Relay, path, name string) string {
	alone := path + ".alone"
	f, err := os.OpenFile(alone, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return "not alone: " + err.Error()
	}
	_ = f.Close()
	if _, err := r.IssueKey(context.Background(), KeyRequest{Name: name}); err != nil {
		return err.Error()
	}
	time.Sleep(5 * time.Millisecond)
	if err := os.Remove(alone); err != nil {
		return err.Error()
	}
	if err := r.Shutdown(context.Background()); err != nil {
		return err.Error()
	}

	return "ok"
}

type lockChild struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Scanner
}

func startLockChild(t *testing.T, path, once string) *lockChild {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestStateLockChild$")
	cmd.Env = append(os.Environ(), lockChildPath+"="+path, lockChildOnce+"="+once)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	c := &lockChild{cmd: cmd, in: in, out: bufio.NewScanner(out)}
	t.Cleanup(c.kill)

	return c
}

// kill ends the process without any of its own code, as kill -9 does.
func (c *lockChild) kill() {
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
}

func (c *lockChild) hears(t *testing.T) string {
	t.Helper()
	for c.out.Scan() {
		if s, ok := strings.CutPrefix(c.out.Text(), childSays); ok {
			return s
		}
	}
	require.FailNow(t, "the other process ended")

	return ""
}

func (c *lockChild) do(t *testing.T, what string) {
	t.Helper()
	_, err := io.WriteString(c.in, what+"\n")
	require.NoError(t, err)
	require.Equal(t, "done <nil>", c.hears(t))
}

// The second process starts once the first has ended, in whatever way, and
// with what the first saved last, also what it saved during the wait.
func TestSecondProcessWaitsForTheFirst(t *testing.T) {
	skipWithoutLocks(t)
	for name, end := range map[string]func(*testing.T, *lockChild){
		"shut down": func(t *testing.T, c *lockChild) { t.Helper(); c.do(t, "shutdown") },
		"killed":    func(_ *testing.T, c *lockChild) { c.kill() },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "relay.json")
			first := startLockChild(t, path, "")
			require.Equal(t, "started", first.hears(t))
			first.do(t, "before")

			var second *Relay
			var err error
			started := make(chan struct{})
			go func() {
				defer close(started)
				second, err = stateRelay(t, path, nil)
			}()
			select {
			case <-started:
				require.FailNow(t, "New did not wait", "%v", err)
			case <-time.After(300 * time.Millisecond):
			}
			first.do(t, "during the wait")
			end(t, first)
			<-started
			require.NoError(t, err)
			defer crash(second)
			assert.ElementsMatch(t, []string{"before", "during the wait"}, keyNames(t, second))
		})
	}
}

func TestSecondProcessGivesUp(t *testing.T) {
	skipWithoutLocks(t)
	path := filepath.Join(t.TempDir(), "relay.json")
	first := startLockChild(t, path, "")
	require.Equal(t, "started", first.hears(t))
	synctest.Test(t, func(t *testing.T) { requireInUse(t, path) })
	first.do(t, "still works")
	first.kill()
	r, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	defer crash(r)
	assert.Equal(t, []string{"still works"}, keyNames(t, r))
}

// Each of ten processes that start together has the file for itself, and
// none loses the key of another.
func TestProcessesTakeTurns(t *testing.T) {
	skipWithoutLocks(t)
	path := filepath.Join(t.TempDir(), "relay.json")
	const n = 10
	children := make([]*lockChild, n)
	for i := range children {
		children[i] = startLockChild(t, path, fmt.Sprint("key ", i))
	}
	for _, c := range children {
		assert.Equal(t, "ok", c.hears(t))
	}
	r, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	defer crash(r)
	assert.Len(t, keyNames(t, r), n)
}

// A program the application started does not keep the lock.
func TestChildDoesNotInheritTheLock(t *testing.T) {
	skipWithoutLocks(t)
	path := filepath.Join(t.TempDir(), "relay.json")
	r, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	child := startLockChild(t, "none", "")
	require.Equal(t, "started", child.hears(t))
	// Only closed, not unlocked: what the end of the process does.
	require.NoError(t, r.api.lock.Close())
	r, err = stateRelay(t, path, nil)
	require.NoError(t, err)
	crash(r)
}

// --- One process ---

func TestStateLockFile(t *testing.T) {
	skipWithoutLocks(t)
	path := filepath.Join(t.TempDir(), "relay.json")
	r, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	require.NoError(t, r.Shutdown(t.Context()))
	info, err := os.Stat(path + ".lock")
	require.NoError(t, err, "it is never deleted")
	assert.Zero(t, info.Size())
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	synctest.Test(t, func(t *testing.T) { requireFree(t, path) })
}

func TestRelaysOfOneProcessShareNoStateFile(t *testing.T) {
	skipWithoutLocks(t)
	path := filepath.Join(t.TempDir(), "relay.json")
	synctest.Test(t, func(t *testing.T) {
		first, err := stateRelay(t, path, nil)
		require.NoError(t, err)
		runtime.GC() // closes a file that nothing refers to
		runtime.GC()
		// It may be of a save in progress: only the holder may remove it.
		temp := filepath.Join(filepath.Dir(path), tempPrefix(path)+"x")
		require.NoError(t, os.WriteFile(temp, nil, 0o600))
		requireInUse(t, path)
		assert.FileExists(t, temp)

		// A wrong option fails at once, whoever has the file.
		start := time.Now()
		_, err = New(Options{AnyAccount: true, API: &APIOptions{
			IngressURL: "https://relay.example/hook", StateFile: path, MaxKeys: -1,
		}})
		require.ErrorIs(t, err, ErrInvalidAPIOptions)
		assert.Zero(t, time.Since(start))

		go func() {
			time.Sleep(10 * time.Second)
			_, err := first.IssueKey(context.Background(), KeyRequest{Name: "last"})
			assert.NoError(t, err)
			assert.NoError(t, first.Shutdown(context.Background()))
		}()
		second, err := stateRelay(t, path, nil)
		require.NoError(t, err)
		assert.Less(t, time.Since(start), 11*time.Second)
		assert.Equal(t, []string{"last"}, keyNames(t, second))

		// The lock is the second relay's: the first cannot give it up.
		require.NoError(t, first.Shutdown(context.Background()))
		requireInUse(t, path)
		require.NoError(t, second.Shutdown(context.Background()))
		requireFree(t, path)
	})
}

// The lock is held until the last write is over, whichever Shutdown has
// returned before it.
func TestLockOutlivesTheLastSave(t *testing.T) {
	skipWithoutLocks(t)
	path := filepath.Join(t.TempDir(), "relay.json")
	synctest.Test(t, func(t *testing.T) {
		r, err := stateRelay(t, path, nil)
		require.NoError(t, err)
		issued, err := r.IssueKey(t.Context(), KeyRequest{Name: "revoked"})
		require.NoError(t, err)
		write, finish := r.api.write, make(chan struct{})
		r.api.write = func(path string, data []byte) error {
			<-finish

			return write(path, data)
		}
		go func() { assert.NoError(t, r.RevokeKey(context.Background(), issued.Info.ID)) }()
		synctest.Wait()

		ended, cancel := context.WithCancel(context.Background())
		cancel()
		first := make(chan error, 1)
		go func() { first <- r.Shutdown(ended) }()
		synctest.Wait()
		require.ErrorIs(t, r.Shutdown(ended), context.Canceled, "it does not wait for the first")
		requireInUse(t, path)
		require.Empty(t, first, "it waits for the save")

		close(finish)
		<-first
		next, err := stateRelay(t, path, nil)
		require.NoError(t, err)
		assert.Empty(t, keyNames(t, next), "the revocation was saved before the lock was free")

		// Nothing the stopped relay is asked for writes the next one's file.
		r.api.write = func(string, []byte) error {
			t.Error("written without the lock")

			return nil
		}
		_, err = r.IssueKey(context.Background(), KeyRequest{})
		require.Error(t, err)
		require.NoError(t, next.Shutdown(context.Background()))
	})
}

func TestNewThatFailsLeavesTheFileFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	for name, content := range map[string]string{
		"damaged":    "{",
		"bad target": `{"version":1,"keys":[],"targets":[{"id":"x"}]}`,
		"restore": `{"version":1,"keys":[],"targets":[{"id":"x","url":"https://a.example/","owner":"admin","slot":false,` +
			`"filter":{},"paused":false,"createdAt":1,"lastSuccessAt":null,"failingSince":null}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			_, err := stateRelay(t, path, nil)
			require.ErrorIs(t, err, errState)
			require.NoError(t, os.Remove(path))
			synctest.Test(t, func(t *testing.T) { requireFree(t, path) })
		})
	}
}

func TestOneLockForEverySpellingOfThePath(t *testing.T) {
	skipWithoutLocks(t)
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "real", "sub"), 0o700))
	if err := os.Symlink(filepath.Join(root, "real", "sub"), filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	t.Chdir(root)
	sep := string(filepath.Separator)
	r, err := stateRelay(t, filepath.Join(root, "real", "relay.json"), nil)
	require.NoError(t, err)
	defer crash(r)
	spellings := []string{filepath.Join("real", "relay.json"), "real" + sep + "sub" + sep + ".." + sep + "relay.json"}
	if runtime.GOOS != "windows" { // which takes ".." off before it follows the link
		// As the rename of a save does; filepath.Clean would make it ./relay.json.
		spellings = append(spellings, "link/../relay.json")
	}
	for _, path := range spellings {
		synctest.Test(t, func(t *testing.T) { requireInUse(t, path) })
	}
}

// A relative path means the directory New was called in, also when the
// program changes it later: the saves, their temporary files and the lock
// stay at one file.
func TestRelativeStateFileStaysWhereItWas(t *testing.T) {
	skipWithoutLocks(t)
	first, later := t.TempDir(), t.TempDir()
	t.Chdir(first)
	r, err := stateRelay(t, "relay.json", nil)
	require.NoError(t, err)
	t.Chdir(later)
	_, err = r.IssueKey(t.Context(), KeyRequest{Name: "after the change"})
	require.NoError(t, err)
	entries, err := os.ReadDir(later)
	require.NoError(t, err)
	assert.Empty(t, entries)

	path := filepath.Join(first, "relay.json")
	synctest.Test(t, func(t *testing.T) { requireInUse(t, path) })
	require.NoError(t, r.Shutdown(t.Context()))
	next, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	defer crash(next)
	assert.Equal(t, []string{"after the change"}, keyNames(t, next))
}

func TestRelativeStateFileWithoutAWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the working directory cannot be removed")
	}
	gone, dir := filepath.Join(t.TempDir(), "gone"), t.TempDir()
	require.NoError(t, os.Mkdir(gone, 0o700))
	t.Chdir(gone)
	require.NoError(t, os.Remove(gone))
	if _, err := os.Getwd(); err == nil {
		t.Skip("the system still names the removed directory")
	}
	var errs []error
	_, err := stateRelay(t, "relay.json", &errs)
	require.ErrorIs(t, err, errState)
	require.ErrorIs(t, err, fs.ErrNotExist)
	assert.Contains(t, err.Error(), "working directory")
	assert.Empty(t, errs, "it is no missing lock")

	r, err := stateRelay(t, filepath.Join(dir, "relay.json"), nil)
	require.NoError(t, err, "an absolute path does not need it")
	crash(r)
}

func TestWithoutStateFileNothingIsLocked(t *testing.T) {
	t.Chdir(t.TempDir())
	r := newAPIRelay(t, APIOptions{})
	assert.Nil(t, r.api.lock)
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// --- A lock that cannot be had ---

func TestLockFileThatCannotBeCreatedIsOneWarning(t *testing.T) {
	skipWithoutLocks(t)
	skipAsRoot(t)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	path := filepath.Join(dir, "relay.json")
	for range 2 { // both start
		var errs []error
		_, err := stateRelay(t, path, &errs)
		require.NoError(t, err)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], fs.ErrPermission)
		require.ErrorIs(t, errs[0], errState)
		assert.NotContains(t, errs[0].Error(), dir)
		assert.Contains(t, errs[0].Error(), "its lock file")
	}
}

func TestLockFileThatCannotBeOpened(t *testing.T) {
	skipWithoutLocks(t)
	skipAsRoot(t)
	path := filepath.Join(t.TempDir(), "relay.json")
	for mode, opens := range map[os.FileMode]bool{0: false, 0o100: false, 0o200: true, 0o400: true, 0o600: true} {
		t.Run(mode.String(), func(t *testing.T) {
			lock := path + ".lock"
			_ = os.Remove(lock)
			require.NoError(t, os.WriteFile(lock, nil, 0o600))
			require.NoError(t, os.Chmod(lock, mode))
			synctest.Test(t, func(t *testing.T) {
				if opens {
					r, err := stateRelay(t, path, nil)
					require.NoError(t, err)
					requireInUse(t, path)
					crash(r)

					return
				}
				start := time.Now()
				_, err := stateRelay(t, path, nil)
				require.ErrorIs(t, err, ErrStateFileInUse)
				require.ErrorIs(t, err, fs.ErrPermission)
				assert.Contains(t, err.Error(), strconv.Quote(lock))
				assert.Zero(t, time.Since(start), "waiting does not help")
			})
		})
	}
}

// What the system answers, step by step.
func TestStateLockAnswers(t *testing.T) {
	denied := func(path string) error { return &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission} }
	// appears makes the file, of another user, just before the attempt to
	// create it.
	appears := func(readable bool) func(string, int, os.FileMode) (*os.File, error) {
		return func(path string, flag int, perm os.FileMode) (*os.File, error) {
			if flag&os.O_CREATE != 0 {
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					return nil, err
				}

				return nil, denied(path)
			}
			f, err := os.OpenFile(path, flag, perm)
			if err == nil && (!readable || flag != os.O_RDONLY) {
				_ = f.Close()

				return nil, denied(path)
			}

			return f, err
		}
	}
	for name, tt := range map[string]struct {
		open  func(string, int, os.FileMode) (*os.File, error)
		try   error
		wait  time.Duration
		inUse bool // else the error is a warning
		cause error
	}{
		"taken":       {},
		"no locks":    {try: errors.ErrUnsupported, cause: errors.ErrUnsupported},
		"cannot open": {open: appears(false), inUse: true, cause: fs.ErrPermission},
		"can be read": {open: appears(true)},
		"not creatable": {
			open: func(path string, flag int, perm os.FileMode) (*os.File, error) {
				if flag&os.O_CREATE != 0 {
					return nil, denied(path)
				}

				return os.OpenFile(path, flag, perm)
			},
			cause: fs.ErrPermission,
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "relay.json.lock")
			synctest.Test(t, func(t *testing.T) {
				l := stateLocker{open: os.OpenFile, try: func(*os.File) error { return tt.try }}
				if tt.open != nil {
					l.open = tt.open
				}
				start := time.Now()
				f, err := l.take(path)
				assert.Equal(t, tt.wait, time.Since(start))
				if !tt.inUse && tt.cause == nil {
					require.NoError(t, err)
					require.NoError(t, f.Close())

					return
				}
				assert.Nil(t, f)
				require.Error(t, err)
				assert.Equal(t, tt.inUse, errors.Is(err, ErrStateFileInUse), "%v", err)
				if tt.cause != nil {
					require.ErrorIs(t, err, tt.cause)
				}
			})
		})
	}
}

func TestSystemWithoutLocksWarnsOnce(t *testing.T) {
	if canLock {
		t.Skip("this system has locks")
	}
	var errs []error
	path := filepath.Join(t.TempDir(), "relay.json")
	_, err := stateRelay(t, path, &errs)
	require.NoError(t, err)
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], errors.ErrUnsupported)
}

// Something at the path of the lock file that is no file stops New before it
// reads the state file.
func TestLockPathThatIsNoFile(t *testing.T) {
	skipWithoutLocks(t)
	for name, put := range map[string]func(lock string) error{
		"directory":           func(lock string) error { return os.Mkdir(lock, 0o700) },
		"directory, readable": func(lock string) error { return os.Mkdir(lock, 0o500) },
		"looping link":        func(lock string) error { return os.Symlink(filepath.Base(lock), lock) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "relay.json")
			require.NoError(t, os.WriteFile(path, []byte("no state"), 0o600))
			if err := put(path + ".lock"); err != nil {
				t.Skip(err)
			}
			var errs []error
			r, err := stateRelay(t, path, &errs)
			assert.Nil(t, r)
			require.ErrorContains(t, err, strconv.Quote(path+".lock"))
			require.NotErrorIs(t, err, ErrStateFileInUse)
			assert.Empty(t, errs)

			require.NoError(t, os.Remove(path+".lock"))
			require.NoError(t, os.Remove(path))
			r, err = stateRelay(t, path, &errs)
			require.NoError(t, err)
			crash(r)
		})
	}
}
