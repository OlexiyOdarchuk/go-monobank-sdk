package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// stateVersion is the version of the state file's format, which is
// private to this package (monobank-rs has its own).
const stateVersion = 1

// stateFile is the content of APIOptions.StateFile. A key is stored as
// its SHA-256, never itself; a target with its full URL. Targets from code
// are not in it.
type stateFile struct {
	Version int            `json:"version"`
	Keys    []stateKey     `json:"keys"`
	Targets []storedTarget `json:"targets,omitempty"`
}

type stateKey struct {
	ID         string `json:"id"`
	SHA256     string `json:"sha256"`
	Name       string `json:"name"`
	Scope      Filter `json:"scope"`
	MaxTargets int    `json:"maxTargets"`
	ExpiresAt  *int64 `json:"expiresAt"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt *int64 `json:"lastUsedAt"`
}

// errState wraps every error of reading or writing the state file.
var errState = errors.New("relay: state file")

// fileError keeps the operation and the cause of a file error and drops
// the path, which may say more about the machine than a log should.
func fileError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%w: %s: %w", errState, pe.Op, pe.Err)
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return fmt.Errorf("%w: %s: %w", errState, le.Op, le.Err)
	}

	return fmt.Errorf("%w: %w", errState, err)
}

func unixPtr(t time.Time) *int64 {
	if t.IsZero() {
		return nil
	}
	s := t.Unix()

	return &s
}

func fromUnixPtr(s *int64) time.Time {
	if s == nil {
		return time.Time{}
	}

	return time.Unix(*s, 0)
}

// tempPrefix is the start of the name of path's temporary files: tied to
// the state file, so relays with state files in one directory never touch
// each other's.
func tempPrefix(path string) string { return "." + filepath.Base(path) + ".tmp-" }

// removeStaleTemps removes temporary files a write of path left behind
// when the process stopped in the middle of it.
func removeStaleTemps(path string) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := tempPrefix(path)
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), prefix) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// loadState reads the keys and the targets registered over HTTP from path.
// A file that does not exist is an empty state. A file others may read or
// write is made 0600.
func loadState(path string) (map[string]*apiKey, []storedTarget, error) {
	removeStaleTemps(path)
	keys := make(map[string]*apiKey)
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, nil, fileError(err)
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return keys, nil, nil
	}
	if err != nil {
		return nil, nil, fileError(err)
	}
	st, err := parseState(data)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errState, err)
	}
	for i, sk := range st.Keys {
		k, err := sk.key()
		if err != nil {
			return nil, nil, fmt.Errorf("%w: key %d: %w", errState, i, err)
		}
		if keys[k.id] != nil {
			return nil, nil, fmt.Errorf("%w: key %d: the id appears twice", errState, i)
		}
		keys[k.id] = k
	}
	now := time.Now()
	for id, k := range keys {
		// Expired keys are revoked, and their targets with them; the file
		// loses them at its next write.
		if k.expired(now) {
			delete(keys, id)
			st.Targets = slices.DeleteFunc(st.Targets, func(t storedTarget) bool { return t.Owner == id })
		}
	}

	return keys, st.Targets, nil
}

// absolutePath fixes a relative path to the working directory of now, so
// that a later change of it moves neither the saves nor the lock.
func absolutePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("%w: the path is relative and the working directory is unknown: %w", errState, withoutPath(err))
	}
	if runtime.GOOS == "windows" {
		// Also for a path relative to a drive, such as C:relay.json.
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", fileError(err)
		}

		return abs, nil
	}

	// Not filepath.Abs, which cleans: "link/../relay.json" would be another
	// file when link is a symbolic link.
	return dir + string(filepath.Separator) + path, nil
}

// checkDirectory fails when there is no directory for the state file at path,
// an absolute one. Without this New would start without a lock, and a second
// relay could join it once somebody has made the directory. Any other trouble
// is left to the lock and to the reading of the file.
func checkDirectory(path string) error {
	// Not filepath.Dir, which cleans: see absolutePath.
	dir, _ := filepath.Split(path)
	// Windows looks up "file\" as a name that is not valid.
	separator := func(r rune) bool { return r == filepath.Separator || r == '/' && runtime.GOOS == "windows" }
	if d := strings.TrimRightFunc(dir, separator); len(d) > len(filepath.VolumeName(dir)) {
		dir = d
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: its directory does not exist: %w", errState, withoutPath(err))
	case errors.Is(err, syscall.ENOTDIR), err == nil && !info.IsDir():
		return fmt.Errorf("%w: its directory does not exist, as a part of the path is not a directory: %w",
			errState, fs.ErrNotExist)
	}

	return nil
}

// openState locks the state file and puts what it holds in memory. Nothing
// of it is read before the lock is held: the process that has it may still
// write. Without a lock to be had, the relay works as if alone, with one
// warning; without a directory for the file it does not start.
func (a *api) openState() (err error) {
	a.stateFile, err = absolutePath(a.stateFile)
	if err != nil {
		return err
	}
	if err := checkDirectory(a.stateFile); err != nil {
		return err
	}
	a.lock, err = lockStateFile(a.stateFile)
	if _, warns := errors.AsType[*noLockError](err); err != nil && !warns {
		return err
	}
	if err != nil {
		a.warnings = append(a.warnings, fmt.Errorf(
			"%w: its lock file gave no lock, so nothing keeps out a second process with the same state file: %w",
			errState, withoutPath(err)))
	}
	defer func() {
		if err != nil {
			releaseStateFile(a.lock)
			a.lock = nil
		}
	}()
	keys, stored, err := loadState(a.stateFile)
	if err != nil {
		return err
	}
	a.keys = keys

	return a.restoreTargets(stored)
}

func (sk *stateKey) key() (*apiKey, error) {
	if !validKeyID(sk.ID) {
		return nil, errors.New("the id is not a key id")
	}
	digest, err := hex.DecodeString(sk.SHA256)
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New("sha256 is not a SHA-256 in hex")
	}
	expiresAt := sk.ExpiresAt
	if expiresAt != nil && *expiresAt > maxExpiry {
		// Written when the maximum was later.
		latest := maxExpiry
		expiresAt = &latest
	}
	// parseState has checked maxTargets and the scope.
	k := &apiKey{
		id:        sk.ID,
		createdAt: time.Unix(sk.CreatedAt, 0),
		meta: keyMeta{
			name:       sk.Name,
			scope:      sk.Scope,
			maxTargets: sk.MaxTargets,
			expiresAt:  fromUnixPtr(expiresAt),
		},
	}
	copy(k.digest[:], digest)
	if sk.LastUsedAt != nil {
		k.lastUsed.Store(*sk.LastUsedAt)
	}

	return k, nil
}

// lockChanges waits until no other change of the keys or targets is in
// progress, or until ctx ends. A change holds the lock until the state
// file has it: changes cannot build on one that then fails, and the file
// always gets them in order. Checks of a key do not take it, so a slow
// disk holds up other changes only.
//
// A change somebody asked for takes the lock with startChange; without it
// is the relay's own work, which Shutdown waits for anyway.
func (a *api) lockChanges(ctx context.Context) error {
	select {
	case a.changing <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startChange is lockChanges for a change asked for over HTTP or in Go. It
// refuses with webhook.ErrShuttingDown once Shutdown was called: the state
// file may be the next process's by then. Shutdown waits for a change that
// has the lock already.
func (a *api) startChange(ctx context.Context) error {
	if err := a.lockChanges(ctx); err != nil {
		return err
	}
	if a.stopping() {
		a.unlockChanges()

		return webhook.ErrShuttingDown
	}

	return nil
}

// endChanges waits until the change in progress, if any, has ended, and
// gives up the lock of the state file. Shutdown calls it once the workers
// have ended: a change that gets its turn later sees that the relay is
// stopping and writes nothing. A second call finds no lock to give up.
func (a *api) endChanges() {
	a.changing <- struct{}{}
	releaseStateFile(a.lock)
	a.lock = nil
	<-a.changing
}

// unlockChanges ends the change and then reports its warnings: OnError
// may change keys itself.
func (a *api) unlockChanges() { a.reportAll(a.endChange()) }

// endChange ends the change and returns its warnings, for the caller to
// report.
func (a *api) endChange() []error {
	warnings := a.warnings
	a.warnings = nil
	<-a.changing

	return warnings
}

func (a *api) reportAll(errs []error) {
	for _, err := range errs {
		a.report(err)
	}
}

// save writes the keys the relay holds, and targets, to the state file;
// changing is held. With changed, the file gets it in place of the key
// with its id, or as a new one. The caller puts a changed key or list of
// targets in memory only once it is saved. An error means that the file is
// as it was.
func (a *api) save(changed *apiKey, targets []registration) error {
	a.mu.RLock()
	keys := make([]stateKey, 0, len(a.keys)+1)
	for id, k := range a.keys {
		if changed == nil || id != changed.id {
			keys = append(keys, k.stored())
		}
	}
	// The revocations this write saves. One of the changed key came after
	// the caller read it, and is not among them.
	revoked := make([]string, 0, len(a.revoked))
	for id := range a.revoked {
		if changed == nil || id != changed.id {
			revoked = append(revoked, id)
		}
	}
	// The targets of the keys written above, and those without a key.
	// A target from code is not saved.
	stored := make([]storedTarget, 0, len(targets))
	for _, g := range targets {
		ofKey := validKeyID(g.owner)
		if g.owner != ownerStatic &&
			(!ofKey || a.keys[g.owner] != nil || (changed != nil && g.owner == changed.id)) {
			stored = append(stored, g.stored())
		}
	}
	a.mu.RUnlock()
	if changed != nil {
		keys = append(keys, changed.stored())
	}
	if a.stateFile != "" {
		data, err := json.MarshalIndent(stateFile{Version: stateVersion, Keys: keys, Targets: stored}, "", "  ")
		if err != nil {
			return fmt.Errorf("%w: %w", errState, err)
		}
		err = a.write(a.stateFile, data)
		var unsynced *dirSyncError
		if errors.As(err, &unsynced) {
			a.warnings = append(a.warnings, err)
		} else if err != nil {
			return err
		}
	}
	a.mu.Lock()
	for _, id := range revoked {
		delete(a.revoked, id)
		a.forgetTargets(id)
	}
	a.mu.Unlock()

	return nil
}

func (k *apiKey) stored() stateKey {
	info := k.info()

	return stateKey{
		ID:         k.id,
		SHA256:     hex.EncodeToString(k.digest[:]),
		Name:       info.Name,
		Scope:      info.Scope,
		MaxTargets: info.MaxTargets,
		ExpiresAt:  unixPtr(info.ExpiresAt),
		CreatedAt:  info.CreatedAt.Unix(),
		LastUsedAt: unixPtr(info.LastUsedAt),
	}
}

// dirSyncError is an error of syncing the state file's directory, after
// the new file is in place: the change is made, but might not outlive a
// power loss.
type dirSyncError struct{ err error }

func (e *dirSyncError) Error() string {
	return "relay: the directory of the state file could not be synced: " + e.err.Error()
}

func (e *dirSyncError) Unwrap() error { return e.err }

// writeFileAtomic replaces path with data: the file at path is either the
// old one or the new one, never a part. A *dirSyncError means that the new
// one is in place; after any other error it is the old one.
func writeFileAtomic(path string, data []byte) error {
	if err := replaceFile(path, data); err != nil {
		return err
	}
	// The rename is durable once the directory is synced.
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil //nolint:nilerr // a directory that cannot be opened cannot be synced; the file is in place
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return &dirSyncError{err: fileError(err)}
	}

	return nil
}

func replaceFile(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, tempPrefix(path)+"*")
	if err != nil {
		return fileError(err)
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	// CreateTemp makes the file 0600 already; Chmod states it, whatever
	// the platform's default.
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()

		return fileError(err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()

		return fileError(err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()

		return fileError(err)
	}
	if err := f.Close(); err != nil {
		return fileError(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fileError(err)
	}

	return nil
}
