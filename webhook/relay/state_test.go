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
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".relay-state-*"))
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
