package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stateRelay(t *testing.T, path string, errs *[]error) (*Relay, error) {
	t.Helper()
	var mu sync.Mutex

	return New(Options{
		AnyAccount: true,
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

	crash(r)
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
	crash(again)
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

// member is one member of a JSON object as text, so that a test can leave
// one out, repeat it or misspell it.
type member struct{ name, value string }

func object(ms []member) string {
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = strconv.Quote(m.name) + ":" + m.value
	}

	return "{" + strings.Join(parts, ",") + "}"
}

// with returns ms with the value of name replaced.
func with(ms []member, name, value string) []member {
	out := slices.Clone(ms)
	for i := range out {
		if out[i].name == name {
			out[i].value = value
		}
	}

	return out
}

const (
	stateKeyID    = "abcdefgh23"
	stateTargetID = "abcdefgh234567ab"
	statePath     = "path-secret"
)

// The rows of a state file with every field the relay writes.
func fullKey() []member {
	return []member{
		{"id", `"` + stateKeyID + `"`}, {"sha256", `"` + strings.Repeat("ab", sha256.Size) + `"`}, {"name", `"family"`},
		{"scope", `{"accounts":["jar-1"]}`}, {"maxTargets", "2"}, {"expiresAt", "null"}, {"createdAt", "1798646548"},
		{"lastUsedAt", "null"},
	}
}

func fullTarget() []member {
	return []member{
		{"id", `"` + stateTargetID + `"`}, {"url", `"https://budget.example.com/` + statePath + `"`}, {"filter", `{}`},
		{"owner", `"` + stateKeyID + `"`}, {"slot", "true"}, {"paused", "false"}, {"createdAt", "1798646548"},
		{"lastSuccessAt", "null"}, {"failingSince", "null"},
	}
}

func stateText(key, target []member) string {
	return `{"version":1,"keys":[` + object(key) + `],"targets":[` + object(target) + `]}`
}

func loadText(t *testing.T, content string) (map[string]*apiKey, []storedTarget, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "relay.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return loadState(path)
}

// refusedState checks that content is refused with a text that has want and
// nothing the file holds.
func refusedState(t *testing.T, content, want string) {
	t.Helper()
	_, _, err := loadText(t, content)
	require.ErrorIs(t, err, errState)
	assert.Contains(t, err.Error(), want)
	for _, secret := range []string{stateKeyID, strings.Repeat("ab", 8), "family", "jar-1", stateTargetID, "budget", statePath, "17986"} {
		assert.NotContains(t, err.Error(), secret, "a value of the file")
	}
}

func TestStateFileWithEveryFieldLoads(t *testing.T) {
	keys, targets, err := loadText(t, " "+stateText(fullKey(), fullTarget())+"\n\t ")
	require.NoError(t, err, "whitespace around the object is not text after it")
	require.Contains(t, keys, stateKeyID)
	assert.Equal(t, []string{"jar-1"}, keys[stateKeyID].meta.scope.Accounts)
	require.Len(t, targets, 1)
	assert.Equal(t, "https://budget.example.com/"+statePath, targets[0].URL)
	assert.True(t, targets[0].Slot)

	// A time before 1970 is what a machine with a wrong clock writes.
	_, _, err = loadText(t, stateText(with(fullKey(), "createdAt", "-5"), with(fullTarget(), "createdAt", "-5")))
	require.NoError(t, err)

	// The earliest expiry that is no damage; the key has expired since.
	keys, _, err = loadText(t, stateText(with(fullKey(), "expiresAt", "0"), fullTarget()))
	require.NoError(t, err)
	assert.Empty(t, keys)

	// The writer leaves these out when they are empty.
	_, targets, err = loadText(t, `{"version":1,"keys":[]}`)
	require.NoError(t, err)
	assert.Empty(t, targets)
	noSlot := slices.DeleteFunc(with(fullTarget(), "owner", `"admin"`), func(m member) bool { return m.name == "slot" })
	_, targets, err = loadText(t, stateText(fullKey(), noSlot))
	require.NoError(t, err)
	assert.False(t, targets[0].Slot)
}

// A file may hold a later expiry than the relay takes now: the key is kept,
// with the maximum.
func TestStoredExpiryOverTheMaximumIsTheMaximum(t *testing.T) {
	const maximum = 253402207200 // 9999-12-30T22:00:00Z
	for value, want := range map[string]int64{
		"253402207199": maximum - 1, "253402207200": maximum, "253402207201": maximum,
		"253402300799": maximum, "9223372036854775807": maximum,
	} {
		keys, _, err := loadText(t, stateText(with(fullKey(), "expiresAt", value), fullTarget()))
		require.NoError(t, err, value)
		require.Contains(t, keys, stateKeyID, value)
		assert.Equal(t, want, keys[stateKeyID].info().ExpiresAt.Unix(), value)
	}
}

// In one file: a URL that an earlier version took holds its target back, and
// the relay starts; a field missing or repeated next to it stops the start.
func TestOldURLIsHeldBackAndDamageIsRefused(t *testing.T) {
	old := with(with(fullTarget(), "id", `"zzzzzzzzzzzzzzzz"`), "url", `"https://old.example.com/a b"`)
	file := func(second []member) string {
		return `{"version":1,"keys":[` + object(fullKey()) + `],"targets":[` + object(old) + "," + object(second) + `]}`
	}
	load := func(content string) (*Relay, []error, error) {
		path := filepath.Join(t.TempDir(), "relay.json")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		var errs []error
		r, err := stateRelay(t, path, &errs)

		return r, errs, err
	}
	r, errs, err := load(file(fullTarget()))
	require.NoError(t, err)
	held := make(map[string]bool)
	for _, g := range r.registrations(true) {
		held[g.target.host] = g.heldBack
	}
	assert.Equal(t, map[string]bool{"old.example.com": true, "budget.example.com": false}, held)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "target zzzzzzzzzzzzzzzz of "+stateKeyID+" is paused")
	assert.NotContains(t, errs[0].Error(), "a b")

	_, _, err = load(file(slices.DeleteFunc(fullTarget(), func(m member) bool { return m.name == "filter" })))
	require.ErrorIs(t, err, errState)
	assert.Contains(t, err.Error(), `target 1: the field "filter" is missing`)
	_, _, err = load(file(append(fullTarget(), member{"paused", "true"})))
	require.ErrorIs(t, err, errState)
	assert.Contains(t, err.Error(), `target 1: the field "paused" appears more than once`)
}

// A field that is missing, repeated, misspelled or of another type stops
// the start. The error has the field and the entry's index.
func TestStateFileFieldsAreRequiredAndExact(t *testing.T) {
	const unknown = "it has a field that this version does not know"
	nullable := []string{"expiresAt", "lastUsedAt", "lastSuccessAt", "failingSince"}
	for _, row := range []struct {
		what string
		full []member
		file func([]member) string
	}{
		{"key 1", fullKey(), func(ms []member) string {
			first := with(fullKey(), "id", `"zzzzzzzzzz"`)

			return `{"version":1,"keys":[` + object(first) + "," + object(ms) + `]}`
		}},
		{"target 1", fullTarget(), func(ms []member) string {
			first := with(fullTarget(), "id", `"zzzzzzzzzzzzzzzz"`)

			return `{"version":1,"keys":[],"targets":[` + object(first) + "," + object(ms) + `]}`
		}},
	} {
		_, _, err := loadText(t, row.file(row.full))
		require.NoError(t, err)
		plus := func(m member) string { return row.file(append(slices.Clone(row.full), m)) }
		for i, m := range row.full {
			t.Run(row.what+" "+m.name, func(t *testing.T) {
				where := row.what + ": the field \"" + m.name + "\" "
				without := slices.Delete(slices.Clone(row.full), i, i+1)
				if m.name != "slot" { // left out when false
					refusedState(t, row.file(without), where+"is missing")
				}
				// The same value twice is a repeat as well.
				refusedState(t, plus(m), where+"appears more than once")
				refusedState(t, plus(member{strings.ToUpper(m.name), m.value}), row.what+": "+unknown)
				wrong := []string{"[]", "1.5", "1e3", "-0"}
				if !slices.Contains(nullable, m.name) {
					wrong = append(wrong, "null")
				}
				for _, v := range wrong {
					refusedState(t, row.file(with(row.full, m.name, v)), where)
				}
			})
		}
		refusedState(t, plus(member{"jar-1", "1"}), row.what+": "+unknown)
	}

	key := object(fullKey())
	for _, tt := range []struct{ name, content, want string }{
		{"no version", `{"keys":[]}`, `the field "version" is missing`},
		{"no keys", `{"version":1}`, `the field "keys" is missing`},
		{"null keys", `{"version":1,"keys":null}`, `the field "keys" must be`},
		{"null targets", `{"version":1,"keys":[],"targets":null}`, `the field "targets" must be`},
		{"version as text", `{"version":"1","keys":[]}`, `the field "version" must be`},
		{"another version", `{"version":2,"rows":[]}`, "version 2 is not 1"},
		{"version 0", `{"version":0,"keys":[]}`, "version 0 is not 1"},
		{"a negative version", `{"version":-1,"keys":[]}`, "version -1 is not 1"},
		{"version twice", `{"version":1,"version":1,"keys":[]}`, `the field "version" appears more than once`},
		{"keys twice", `{"version":1,"keys":[` + key + `],"keys":[]}`, `the field "keys" appears more than once`},
		{"targets twice", `{"version":1,"keys":[],"targets":[],"targets":[]}`, `the field "targets" appears more than once`},
		{"a name in another case", `{"version":1,"Keys":[]}`, `the field "keys" is missing`},
		{"an unknown field", `{"version":1,"keys":[],"jar-1":1}`, unknown},
		{"a key that is not an object", `{"version":1,"keys":[` + key + `,null]}`, "key 1: it is not an object"},
		{"a target that is not an object", `{"version":1,"keys":[],"targets":[[]]}`, "target 0: it is not an object"},
		{"not an object", `[]`, "not a JSON object"},
		{"empty", ``, "not valid JSON"},
		{"cut off", stateText(fullKey(), fullTarget())[:300], "not valid JSON"},
		{"text after the object", `{"version":1,"keys":[]}x`, "not valid JSON"},
		{"another object after it", `{"version":1,"keys":[]}{"version":1,"keys":[]}`, "not valid JSON"},
		{"a closing brace after it", `{"version":1,"keys":[]}}`, "not valid JSON"},
		{"a comma at the end", `{"version":1,"keys":[],}`, "not valid JSON"},
		{"bytes that are not UTF-8", stateText(with(fullKey(), "name", "\"\xff\""), fullTarget()), "not valid JSON"},
		{
			"more targets than a key may have", stateText(with(fullKey(), "maxTargets", "2147483648"), fullTarget()),
			`key 0: the field "maxTargets" must be an integer from 1 to 2147483647`,
		},
		{
			"an expiry before 1970", stateText(with(fullKey(), "expiresAt", "-1"), fullTarget()),
			`key 0: the field "expiresAt" must be unix seconds from 0, or null`,
		},
		{
			// The zero time.Time, which would mean a key that never expires.
			"an expiry in the year 1", stateText(with(fullKey(), "expiresAt", "-62135596800"), fullTarget()),
			`key 0: the field "expiresAt" must be unix seconds from 0, or null`,
		},
		{
			"a repeat inside a scope", stateText(with(fullKey(), "scope", `{"hold":true,"hold":true}`), fullTarget()),
			`key 0: the field "scope" is not a filter`,
		},
		{
			"a scope with an unknown field", stateText(with(fullKey(), "scope", `{"jar-1":true}`), fullTarget()),
			`key 0: the field "scope" is not a filter`,
		},
		{
			"a filter with an empty list", stateText(fullKey(), with(fullTarget(), "filter", `{"accounts":[]}`)),
			`target 0: the field "filter" is not a filter`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) { refusedState(t, tt.content, tt.want) })
	}
}

func TestStateFileThatCannotBeReadIsRefused(t *testing.T) {
	dir := t.TempDir()
	keys := func(rows ...[]member) string {
		texts := make([]string, len(rows))
		for i, row := range rows {
			texts[i] = object(row)
		}

		return `{"version":1,"keys":[` + strings.Join(texts, ",") + `]}`
	}
	for name, content := range map[string]string{
		"not JSON":        `{"version":1,`,
		"another version": `{"version":2,"keys":[]}`,
		"unknown field":   `{"version":1,"keys":[],"extra":1}`,
		"bad id":          keys(with(fullKey(), "id", `"ABC"`)),
		"bad digest":      keys(with(fullKey(), "sha256", `"zz"`)),
		"no targets":      keys(with(fullKey(), "maxTargets", "0")),
		"bad scope":       keys(with(fullKey(), "scope", `{"accounts":[]}`)),
		"repeated id":     keys(fullKey(), fullKey()),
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

	crash(r)
	again, err := stateRelay(t, r.api.stateFile, nil)
	require.NoError(t, err)
	keys, err := again.Keys()
	require.NoError(t, err)
	assert.Len(t, keys, 6)
}

func TestFailedWriteUndoesOnlyItsOwnChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := stateRelay(t, filepath.Join(t.TempDir(), "relay.json"), nil)
		require.NoError(t, err)
		ctx := context.Background()
		entered := make(chan struct{}, 4)
		release := make(chan struct{})
		writeFile := r.api.write
		var calls int
		r.api.write = func(path string, data []byte) error {
			calls++ // writes are serialized by a.changing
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
		synctest.Wait() // the second change waits for the first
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
	})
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
