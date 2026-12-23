package relay

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldWrites makes each write of a relay's state file wait until the test
// says how it ends.
type heldWrites struct {
	started chan struct{}
	results chan error
	count   int // writes are made one at a time
}

func holdWrites(r *Relay) *heldWrites {
	w := &heldWrites{started: make(chan struct{}, 64), results: make(chan error)}
	write := r.api.write
	r.api.write = func(path string, data []byte) error {
		w.count++
		w.started <- struct{}{}
		if err := <-w.results; err != nil {
			return err
		}

		return write(path, data)
	}

	return w
}

// letGo lets every later write through.
func (w *heldWrites) letGo() { close(w.results) }

// overlapRelay is a relay with a state file, and one saved key when
// maxKeys allows it, limited to one account.
func overlapRelay(t *testing.T, maxKeys int) (*Relay, IssuedKey) {
	t.Helper()
	r := newAPIRelay(t, APIOptions{
		AdminSecret: NewSecret(adminSecret), MaxKeys: maxKeys, StateFile: filepath.Join(t.TempDir(), "relay.json"),
	})
	k, err := r.IssueKey(context.Background(), KeyRequest{Name: "old", Scope: Filter{Accounts: []string{"jar-1"}}})
	require.NoError(t, err)

	return r, k
}

// held returns the keys by id, after checking that memory and the state
// file hold the same. When a key was last used is left out: a use is saved
// only with the next change.
func held(t *testing.T, r *Relay) map[string]KeyInfo {
	t.Helper()
	saved, targets, err := loadState(r.api.stateFile)
	require.NoError(t, err)
	var inMemory []storedTarget
	for _, g := range r.registrations(false) {
		if g.owner != ownerStatic {
			inMemory = append(inMemory, g.stored())
		}
	}
	assert.Equal(t, targets, inMemory, "the state file and memory hold the same targets")
	list, err := r.Keys()
	require.NoError(t, err)
	out := make(map[string]KeyInfo, len(list))
	for _, k := range list {
		k.LastUsedAt = time.Time{}
		out[k.ID] = k
	}
	onDisk := make(map[string]KeyInfo, len(saved))
	for id, k := range saved {
		info := k.info()
		info.LastUsedAt = time.Time{}
		onDisk[id] = info
	}
	assert.Equal(t, onDisk, out, "the state file and memory hold the same keys")

	return out
}

func TestFailedUpdateLeavesNothingToTheNext(t *testing.T) {
	for name, second := range map[string]error{"the next is saved": nil, "both fail": errState} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, k := overlapRelay(t, 0)
				ctx := context.Background()
				w := holdWrites(r)
				var err1, err2 error
				var wg sync.WaitGroup
				wg.Go(func() { _, err1 = r.UpdateKey(ctx, k.Info.ID, KeyUpdate{Scope: &Filter{}}) })
				<-w.started
				list, err := r.Keys()
				require.NoError(t, err)
				assert.Equal(t, []string{"jar-1"}, list[0].Scope.Accounts, "a scope not saved yet is not in use")
				wg.Go(func() { _, err2 = r.UpdateKey(ctx, k.Info.ID, KeyUpdate{Name: ptr("new")}) })
				synctest.Wait()
				w.results <- errState
				w.results <- second
				wg.Wait()

				require.ErrorIs(t, err1, errState)
				require.ErrorIs(t, err2, second)
				got := held(t, r)[k.Info.ID]
				assert.Equal(t, []string{"jar-1"}, got.Scope.Accounts, "the failed change of the scope is not applied")
				want := "new"
				if second != nil {
					want = "old"
				}
				assert.Equal(t, want, got.Name)
			})
		})
	}
}

func TestKeyIsNotHeldBeforeItIsSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, k := overlapRelay(t, 0)
		w := holdWrites(r)
		var issueErr error
		var wg sync.WaitGroup
		wg.Go(func() { _, issueErr = r.IssueKey(context.Background(), KeyRequest{Name: "unsaved"}) })
		<-w.started
		list, err := r.Keys()
		require.NoError(t, err)
		assert.Len(t, list, 1, "nobody can change or use a key that is not saved")
		assert.Equal(t, k.Info.ID, list[0].ID)
		w.results <- errState
		wg.Wait()
		require.ErrorIs(t, issueErr, errState)
		assert.Len(t, held(t, r), 1)
	})
}

func TestExpiryThatWasNotSavedRemovesNoKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, k := overlapRelay(t, 0)
		ctx := context.Background()
		w := holdWrites(r)
		var updateErr, issueErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			_, updateErr = r.UpdateKey(ctx, k.Info.ID, KeyUpdate{ExpiresAt: ptr(time.Now().Add(2 * time.Second))})
		})
		<-w.started
		time.Sleep(3 * time.Second) // the disk is slow
		wg.Go(func() { _, issueErr = r.IssueKey(ctx, KeyRequest{}) })
		synctest.Wait()
		w.results <- errState
		w.letGo()
		wg.Wait()
		require.ErrorIs(t, updateErr, errState)
		require.NoError(t, issueErr)
		keys := held(t, r)
		assert.Len(t, keys, 2)
		assert.Contains(t, keys, k.Info.ID)
		assert.True(t, keys[k.Info.ID].ExpiresAt.IsZero())
	})
}

func TestFailedRevocationKeepsMaxKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, k := overlapRelay(t, 1)
		ctx := context.Background()
		w := holdWrites(r)
		var revokeErr, issueErr error
		var wg sync.WaitGroup
		wg.Go(func() { revokeErr = r.RevokeKey(ctx, k.Info.ID) })
		<-w.started
		wg.Go(func() { _, issueErr = r.IssueKey(ctx, KeyRequest{}) })
		synctest.Wait()
		w.results <- errState
		w.letGo()
		wg.Wait()
		require.ErrorIs(t, revokeErr, errState)
		require.ErrorIs(t, issueErr, ErrTooManyKeys)
		assert.Len(t, held(t, r), 1)
		assert.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", k.Key.Reveal(), "").Code,
			"a key whose revocation was not saved works again")
	})
}

// A revocation takes effect at once, whatever the state file is busy
// with, and is in the file when RevokeKey returns.
func TestRevocationDoesNotWaitForTheStateFile(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(r *Relay, id string) error // in progress when the key is revoked
		revoke error                           // how the revocation's write ends
	}{
		"while another key is issued": {
			change: func(r *Relay, _ string) error {
				_, err := r.IssueKey(context.Background(), KeyRequest{Name: "other"})

				return err
			},
		},
		"while the key is changed": {
			change: func(r *Relay, id string) error {
				_, err := r.UpdateKey(context.Background(), id, KeyUpdate{Name: ptr("new")})

				return err
			},
		},
		"not saved, while the key is changed": {
			change: func(r *Relay, id string) error {
				_, err := r.UpdateKey(context.Background(), id, KeyUpdate{Name: ptr("new")})

				return err
			},
			revoke: errState,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, k := overlapRelay(t, 0)
				w := holdWrites(r)
				var changeErr, revokeErr error
				var wg sync.WaitGroup
				wg.Go(func() { changeErr = tt.change(r, k.Info.ID) })
				<-w.started
				wg.Go(func() { revokeErr = r.RevokeKey(context.Background(), k.Info.ID) })
				synctest.Wait()
				rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", k.Key.Reveal(), "")
				assert.Equal(t, http.StatusForbidden, rec.Code, "the key is refused already")
				w.results <- nil
				w.results <- tt.revoke
				wg.Wait()
				require.NoError(t, changeErr)
				require.ErrorIs(t, revokeErr, tt.revoke)
				keys := held(t, r)
				if tt.revoke == nil {
					assert.NotContains(t, keys, k.Info.ID)

					return
				}
				require.Contains(t, keys, k.Info.ID)
				assert.Equal(t, "new", keys[k.Info.ID].Name, "the key comes back as it was saved last")
			})
		})
	}
}

// A revocation another change's write has saved is not written again; one
// that write failed to save is.
func TestRevocationSavedByAnotherChange(t *testing.T) {
	for _, tt := range []struct {
		issue  error
		writes int
	}{{nil, 2}, {errState, 3}} {
		synctest.Test(t, func(t *testing.T) {
			r, k := overlapRelay(t, 0)
			ctx := context.Background()
			w := holdWrites(r)
			var wg sync.WaitGroup
			wg.Go(func() {
				_, err := r.IssueKey(ctx, KeyRequest{Name: "first"})
				assert.NoError(t, err)
			})
			<-w.started
			wg.Go(func() {
				_, err := r.IssueKey(ctx, KeyRequest{Name: "second"})
				assert.ErrorIs(t, err, tt.issue)
			})
			synctest.Wait()
			wg.Go(func() { assert.NoError(t, r.RevokeKey(ctx, k.Info.ID)) })
			synctest.Wait()
			w.results <- nil
			w.results <- tt.issue
			w.letGo()
			wg.Wait()
			assert.Equal(t, tt.writes, w.count)
			assert.NotContains(t, held(t, r), k.Info.ID)
		})
	}
}

func TestChangeStopsWaitingWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, k := overlapRelay(t, 0)
		w := holdWrites(r)
		var wg sync.WaitGroup
		wg.Go(func() {
			_, err := r.IssueKey(context.Background(), KeyRequest{})
			assert.NoError(t, err)
		})
		<-w.started
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, err := r.UpdateKey(ctx, k.Info.ID, KeyUpdate{Name: ptr("new")})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		w.letGo()
		wg.Wait()
		assert.Equal(t, "old", held(t, r)[k.Info.ID].Name)
	})
}

// OnError may use the relay: an error that comes after the state file was
// replaced is reported once other changes can go on.
func TestOnErrorMayChangeKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r *Relay
		var reported []error
		r, err := New(Options{
			AnyAccount: true,
			OnError: func(err error) {
				reported = append(reported, err)
				if len(reported) == 1 {
					_, issueErr := r.IssueKey(context.Background(), KeyRequest{Name: "from OnError"})
					assert.NoError(t, issueErr)
				}
			},
			API: &APIOptions{
				IngressURL: "https://relay.example/mono/hook", StateFile: filepath.Join(t.TempDir(), "relay.json"),
			},
		})
		require.NoError(t, err)
		write := r.api.write
		r.api.write = func(path string, data []byte) error {
			if err := write(path, data); err != nil {
				return err
			}

			return &dirSyncError{err: errState}
		}
		_, err = r.IssueKey(context.Background(), KeyRequest{})
		require.NoError(t, err, "the key is saved")
		assert.Len(t, held(t, r), 2)
		require.Len(t, reported, 2, "each write reported it")
		assert.Contains(t, reported[0].Error(), "could not be synced")
	})
}

// Whatever overlaps, and whichever writes fail, memory and the state file
// hold the same keys afterwards, never more than MaxKeys.
func TestOverlappingChangesKeepMemoryAndFileTheSame(t *testing.T) {
	const maxKeys = 4
	r, _ := overlapRelay(t, maxKeys)
	write := r.api.write
	r.api.write = func(path string, data []byte) error {
		assert.LessOrEqual(t, strings.Count(string(data), `"sha256"`), maxKeys)
		time.Sleep(200 * time.Microsecond) // so that changes overlap
		if rand.IntN(3) == 0 {
			return errState
		}

		return write(path, data)
	}
	ctx := context.Background()
	for range 20 {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				keys, err := r.Keys()
				assert.NoError(t, err)
				assert.LessOrEqual(t, len(keys), maxKeys)
				op := rand.IntN(3)
				if len(keys) == 0 {
					op = 0
				}
				switch op {
				case 0:
					_, err = r.IssueKey(ctx, KeyRequest{Name: "issued"})
				case 1:
					_, err = r.UpdateKey(ctx, keys[rand.IntN(len(keys))].ID, KeyUpdate{Name: ptr("updated")})
				default:
					err = r.RevokeKey(ctx, keys[rand.IntN(len(keys))].ID)
				}
				if err != nil && !errors.Is(err, errState) && !errors.Is(err, ErrTooManyKeys) && !errors.Is(err, ErrKeyNotFound) {
					t.Errorf("unexpected error: %v", err)
				}
			})
		}
		wg.Wait()
		held(t, r)
	}
}

// A key revoked after an update read it is in the file that update
// writes, so its removal is still to be saved.
func TestSavingAChangeDoesNotSaveTheRevocationOfItsKey(t *testing.T) {
	r, k := overlapRelay(t, 0)
	a := r.api
	require.NoError(t, a.lockChanges(context.Background()))
	defer a.unlockChanges()
	a.mu.Lock()
	key := a.keys[k.Info.ID]
	delete(a.keys, key.id)
	a.revoked[key.id] = key
	a.mu.Unlock()
	require.NoError(t, a.save(key, a.targets))
	assert.Contains(t, a.revoked, key.id)
	require.NoError(t, a.save(nil, a.targets))
	assert.Empty(t, a.revoked)
}
