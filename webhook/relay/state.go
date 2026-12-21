package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// stateVersion is the version of the state file's format, which is
// private to this package (monobank-rs has its own).
const stateVersion = 1

// stateFile is the content of APIOptions.StateFile. A key is stored as
// its SHA-256, never itself.
type stateFile struct {
	Targets []storedTarget `json:"targets,omitempty"`
	Version int            `json:"version"`
	Keys    []stateKey     `json:"keys"`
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

// loadState reads the keys from path. A file that does not exist is an
// empty state. A file others may read or write is made 0600.
func (a *api) loadState(path string) (map[string]*apiKey, error) {
	removeStaleTemps(path)
	keys := make(map[string]*apiKey)
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fileError(err)
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return keys, nil
	}
	if err != nil {
		return nil, fileError(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var st stateFile
	if err := dec.Decode(&st); err != nil {
		// The decoder's error may quote the file: only its kind is kept.
		return nil, fmt.Errorf("%w: it cannot be read as JSON of this version", errState)
	}
	if st.Version != stateVersion {
		return nil, fmt.Errorf("%w: version %d is not %d", errState, st.Version, stateVersion)
	}
	for i, sk := range st.Keys {
		k, err := sk.key()
		if err != nil {
			return nil, fmt.Errorf("%w: key %d: %w", errState, i, err)
		}
		if keys[k.id] != nil {
			return nil, fmt.Errorf("%w: key %d: the id appears twice", errState, i)
		}
		keys[k.id] = k
	}
	if err := a.restoreTargets(st.Targets, keys); err != nil {
		return nil, err
	}
	now := time.Now()
	for id, k := range keys {
		// Expired keys are revoked; the file loses them at its next write.
		if k.expired(now) {
			delete(keys, id)
		}
	}

	return keys, nil
}

func (sk *stateKey) key() (*apiKey, error) {
	if !validKeyID(sk.ID) {
		return nil, errors.New("the id is not a key id")
	}
	digest, err := hex.DecodeString(sk.SHA256)
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New("sha256 is not a SHA-256 in hex")
	}
	if err := checkMaxTargets(sk.MaxTargets); err != nil {
		return nil, err
	}
	// Scope was read by Filter.UnmarshalJSON, which validates it.
	k := &apiKey{
		id:        sk.ID,
		createdAt: time.Unix(sk.CreatedAt, 0),
		meta: keyMeta{
			name:       sk.Name,
			scope:      sk.Scope,
			maxTargets: sk.MaxTargets,
			expiresAt:  fromUnixPtr(sk.ExpiresAt),
		},
	}
	copy(k.digest[:], digest)
	if sk.LastUsedAt != nil {
		k.lastUsed.Store(*sk.LastUsedAt)
	}

	return k, nil
}

// changed records a change of the keys; a.mu is held for writing. It
// returns the change's generation, for commit.
func (a *api) changed() uint64 {
	a.gen++

	return a.gen
}

// commit saves the keys after the change of generation gen, made under
// a.mu, which is not held now. The file is written under saveMu alone, so
// a slow disk holds up other changes but not the requests that check a
// key. The snapshot is taken under saveMu: files are written in the order
// of their generations, and a change already in a file written by a later
// commit is not written again. When the write fails, undo reverts the
// change (under a.mu) before any other commit takes a snapshot.
func (a *api) commit(gen uint64, undo func()) error {
	if a.stateFile == "" {
		return nil
	}
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	if a.savedGen >= gen {
		return nil
	}
	a.mu.RLock()
	data, snapGen, err := a.snapshot(a.targets)
	a.mu.RUnlock()
	if err == nil {
		err = a.write(a.stateFile, data)
	}
	if err != nil {
		a.mu.Lock()
		undo()
		a.gen++
		a.mu.Unlock()

		return err
	}
	a.savedGen = snapGen

	return nil
}

// snapshot is the state file's content and its generation; a.mu is held.
func (a *api) snapshot(targets []registration) ([]byte, uint64, error) {
	st := stateFile{Version: stateVersion, Keys: make([]stateKey, 0, len(a.keys))}
	for _, k := range a.keys {
		info := k.info()
		st.Keys = append(st.Keys, stateKey{
			ID:         k.id,
			SHA256:     hex.EncodeToString(k.digest[:]),
			Name:       info.Name,
			Scope:      info.Scope,
			MaxTargets: info.MaxTargets,
			ExpiresAt:  unixPtr(info.ExpiresAt),
			CreatedAt:  info.CreatedAt.Unix(),
			LastUsedAt: unixPtr(info.LastUsedAt),
		})
	}
	for _, reg := range targets {
		if reg.owner != "static" && a.live(reg) {
			st.Targets = append(st.Targets, reg.stored())
		}
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %w", errState, err)
	}

	return data, a.gen, nil
}

// writeFileAtomic replaces path with data: the file at path is either the
// old one or the new one, never a part. report gets an error that comes
// after the new file is in place (syncing the directory), which does not
// undo the change.
func writeFileAtomic(path string, data []byte, report func(error)) (err error) {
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
	// The rename is durable once the directory is synced.
	if d, err := os.Open(dir); err == nil {
		if err := d.Sync(); err != nil {
			report(fmt.Errorf("relay: the directory of the state file could not be synced: %w", fileError(err)))
		}
		_ = d.Close()
	}

	return nil
}
