package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stateRelay(t *testing.T, path string, errs *[]error) (*Relay, error) {
	t.Helper()
	var mu sync.Mutex

	return New(Options{
		OnError: func(err error) {
			mu.Lock()
			defer mu.Unlock()
			if errs != nil {
				*errs = append(*errs, err)
			}
		},
		API: &APIOptions{
			IngressURL:  "https://relay.example/mono/hook",
			AdminSecret: NewSecret(adminSecret),
			StateFile:   path,
		},
	})
}

func TestStateFileKeepsKeysAcrossRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	r, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	_, err = os.Stat(path)
	require.ErrorIs(t, err, os.ErrNotExist, "New writes nothing")

	ctx := context.Background()
	issued, err := r.IssueKey(ctx, KeyRequest{
		Name: "bot", Scope: Filter{Accounts: []string{"jar-1"}}, MaxTargets: 2,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	key := issued.Key.Reveal()

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), key[len(keyPrefix)+keyIDLen+1:], "the key itself is never stored")
	digest := sha256.Sum256([]byte(key))
	assert.Contains(t, string(data), hex.EncodeToString(digest[:]))
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(path), tempPrefix(path)+"*"))
	require.NoError(t, err)
	assert.Empty(t, leftovers)

	// Used once, then a change of another key saves when it was used.
	require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", key, "").Code)
	_, err = r.IssueKey(ctx, KeyRequest{})
	require.NoError(t, err)

	again, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	keys, err := again.Keys()
	require.NoError(t, err)
	require.Len(t, keys, 2)
	var restored KeyInfo
	for _, k := range keys {
		if k.ID == issued.Info.ID {
			restored = k
		}
	}
	assert.Equal(t, "bot", restored.Name)
	assert.Equal(t, []string{"jar-1"}, restored.Scope.Accounts)
	assert.Equal(t, 2, restored.MaxTargets)
	assert.Equal(t, issued.Info.ExpiresAt, restored.ExpiresAt)
	assert.Equal(t, issued.Info.CreatedAt, restored.CreatedAt)
	assert.False(t, restored.LastUsedAt.IsZero())
	assert.Equal(t, http.StatusOK, call(t, again.APIHandler(), http.MethodGet, "/relay/v1/whoami", key, "").Code,
		"the key works after a restart")

	require.NoError(t, again.RevokeKey(ctx, issued.Info.ID))
	third, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	keys, err = third.Keys()
	require.NoError(t, err)
	assert.Len(t, keys, 1)
}

func TestStateFileThatCannotBeWrittenChangesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "relay.json")
	var errs []error
	r, err := stateRelay(t, path, &errs)
	require.NoError(t, err)
	ctx := context.Background()
	issued, err := r.IssueKey(ctx, KeyRequest{Name: "kept"})
	require.NoError(t, err)

	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	_, err = r.IssueKey(ctx, KeyRequest{})
	require.ErrorIs(t, err, errState)
	assert.NotContains(t, err.Error(), dir, "the error does not name the path")
	_, err = r.UpdateKey(ctx, issued.Info.ID, KeyUpdate{Name: ptr("changed")})
	require.ErrorIs(t, err, errState)
	require.ErrorIs(t, r.RevokeKey(ctx, issued.Info.ID), errState)

	keys, err := r.Keys()
	require.NoError(t, err)
	require.Len(t, keys, 1, "nothing was added or removed")
	assert.Equal(t, "kept", keys[0].Name, "nothing was changed")

	rec := call(t, r.APIHandler(), http.MethodPost, "/relay/v1/keys", adminSecret, "{}")
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "INTERNAL_ERROR", errCode(t, rec))
	require.NotEmpty(t, errs)
	for _, e := range errs {
		assert.NotContains(t, e.Error(), dir)
	}
}

func TestStateFileThatCannotBeReadIsRefused(t *testing.T) {
	dir := t.TempDir()
	digest := strings.Repeat("ab", sha256.Size)
	for name, content := range map[string]string{
		"not JSON":        `{"version":1,`,
		"another version": `{"version":2,"keys":[]}`,
		"unknown field":   `{"version":1,"keys":[],"extra":1}`,
		"bad id":          `{"version":1,"keys":[{"id":"ABC","sha256":"` + digest + `","maxTargets":1}]}`,
		"bad digest":      `{"version":1,"keys":[{"id":"abcdefgh23","sha256":"zz","maxTargets":1}]}`,
		"no maxTargets":   `{"version":1,"keys":[{"id":"abcdefgh23","sha256":"` + digest + `"}]}`,
		"bad scope":       `{"version":1,"keys":[{"id":"abcdefgh23","sha256":"` + digest + `","maxTargets":1,"scope":{"accounts":[]}}]}`,
		"repeated id": `{"version":1,"keys":[{"id":"abcdefgh23","sha256":"` + digest + `","maxTargets":1},
			{"id":"abcdefgh23","sha256":"` + digest + `","maxTargets":1}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			_, err := stateRelay(t, path, nil)
			require.ErrorIs(t, err, errState)
			assert.NotContains(t, err.Error(), dir)
		})
	}

	_, err := stateRelay(t, dir, nil)
	require.ErrorIs(t, err, errState, "a directory is not a state file")
	assert.NotContains(t, err.Error(), dir)
}

// waitForGen waits until the relay has recorded n changes.
func waitForGen(t *testing.T, a *api, n uint64) {
	t.Helper()
	require.Eventually(t, func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()

		return a.gen >= n
	}, 5*time.Second, time.Millisecond)
}

func TestSlowStateFileDoesNotHoldUpKeyChecks(t *testing.T) {
	r, err := stateRelay(t, filepath.Join(t.TempDir(), "relay.json"), nil)
	require.NoError(t, err)
	ctx := context.Background()
	known, err := r.IssueKey(ctx, KeyRequest{})
	require.NoError(t, err)

	entered := make(chan struct{}, 16)
	release := make(chan struct{})
	var mu sync.Mutex
	var written []int // how many keys each write held, in order
	writeFile := r.api.write
	r.api.write = func(path string, data []byte) error {
		entered <- struct{}{}
		<-release
		mu.Lock()
		written = append(written, strings.Count(string(data), `"sha256"`))
		mu.Unlock()

		return writeFile(path, data)
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			_, issueErr := r.IssueKey(ctx, KeyRequest{})
			assert.NoError(t, issueErr)
		})
	}
	<-entered // one write waits on the disk
	waitForGen(t, r.api, 6)

	done := make(chan int, 1)
	go func() {
		done <- call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", known.Key.Reveal(), "").Code
	}()
	select {
	case code := <-done:
		assert.Equal(t, http.StatusOK, code)
	case <-time.After(5 * time.Second):
		t.Fatal("a key check waited for the state file")
	}

	close(release)
	wg.Wait()
	require.NotEmpty(t, written)
	for i := 1; i < len(written); i++ {
		assert.Greater(t, written[i], written[i-1], "a later state is never followed by an earlier one")
	}
	assert.Equal(t, 6, written[len(written)-1], "the last write holds every key")

	again, err := stateRelay(t, r.api.stateFile, nil)
	require.NoError(t, err)
	keys, err := again.Keys()
	require.NoError(t, err)
	assert.Len(t, keys, 6)
}

func TestFailedWriteUndoesOnlyItsOwnChange(t *testing.T) {
	r, err := stateRelay(t, filepath.Join(t.TempDir(), "relay.json"), nil)
	require.NoError(t, err)
	ctx := context.Background()
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	writeFile := r.api.write
	var calls int
	r.api.write = func(path string, data []byte) error {
		calls++ // writes are serialized by saveMu
		if calls == 1 {
			entered <- struct{}{}
			<-release

			return errState
		}

		return writeFile(path, data)
	}
	var first, second IssuedKey
	var firstErr, secondErr error
	var wg sync.WaitGroup
	wg.Go(func() { first, firstErr = r.IssueKey(ctx, KeyRequest{Name: "first"}) })
	<-entered
	wg.Go(func() { second, secondErr = r.IssueKey(ctx, KeyRequest{Name: "second"}) })
	waitForGen(t, r.api, 2) // the second key is in memory, waiting to be saved
	close(release)
	wg.Wait()

	require.ErrorIs(t, firstErr, errState)
	assert.Empty(t, first.Key.Reveal())
	require.NoError(t, secondErr)
	keys, err := r.Keys()
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, second.Info.ID, keys[0].ID)
	data, err := os.ReadFile(r.api.stateFile)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), `"sha256"`), "the file holds the second key only")
}

func TestLoadTidiesTheStateFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "relay.json")
	content := `{"version":1,"keys":[]}`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644)) //nolint:gosec // the test widens it on purpose
	require.NoError(t, os.Chmod(path, 0o644))
	stale := filepath.Join(dir, tempPrefix(path)+"123")
	require.NoError(t, os.WriteFile(stale, []byte("half a write"), 0o600))
	foreign := filepath.Join(dir, ".other.json.tmp-123")
	require.NoError(t, os.WriteFile(foreign, []byte("another relay's"), 0o600))

	_, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a file others may read is made 0600")
	_, err = os.Stat(stale)
	require.ErrorIs(t, err, os.ErrNotExist, "a temporary file of an interrupted write is removed")
	_, err = os.Stat(foreign)
	require.NoError(t, err, "another state file's temporary files are left alone")
}
