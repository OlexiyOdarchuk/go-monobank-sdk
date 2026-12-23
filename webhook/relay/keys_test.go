package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A key in the relay-key form whose secret has "_" and "-" in it.
const sampleKey = "mrk_abcdefgh23_" + "A_b-C_d-E_f-G_h-I_j-K_l-M_n-O_p-Q_r-S_t-U_v"

func TestParseKey(t *testing.T) {
	require.Len(t, sampleKey, keyLen)
	tests := []struct {
		name string
		v    string
		id   string
	}{
		{"underscores and hyphens in the secret", sampleKey, "abcdefgh23"},
		{"a secret that starts with an underscore", "mrk_abcdefgh23__" + strings.Repeat("a", 42), "abcdefgh23"},
		{"empty", "", ""},
		{"one character short", sampleKey[:keyLen-1], ""},
		{"one character long", sampleKey + "a", ""},
		{"another prefix", "mrx_" + sampleKey[4:], ""},
		{"upper-case prefix", "MRK_" + sampleKey[4:], ""},
		{"no separator after the id", sampleKey[:14] + "-" + sampleKey[15:], ""},
		{"upper case in the id", "mrk_ABCDEFGH23_" + sampleKey[15:], ""},
		{"0, 1, 8 and 9 are not in the id's alphabet", "mrk_abcdefgh01_" + sampleKey[15:], ""},
		{"padding in the secret", sampleKey[:keyLen-1] + "=", ""},
		{"standard base64 in the secret", sampleKey[:keyLen-1] + "+", ""},
		{"a shorter id and a longer secret", "mrk_abcdefgh2_" + sampleKey[14:], ""},
		{"non-ASCII", sampleKey[:keyLen-2] + "é", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, ok := parseKey(tt.v)
			assert.Equal(t, tt.id != "", ok)
			assert.Equal(t, tt.id, id)
		})
	}
}

func FuzzParseKey(f *testing.F) {
	f.Add(sampleKey)
	f.Add("mrk_")
	f.Add("mrk_abcdefgh23_")
	f.Add(newKey(newKeyID()))
	grammar := regexp.MustCompile(`^mrk_([a-z2-7]{10})_[A-Za-z0-9_-]{43}$`)
	f.Fuzz(func(t *testing.T, v string) {
		id, ok := parseKey(v)
		m := grammar.FindStringSubmatch(v)
		if ok != (m != nil) {
			t.Fatalf("parseKey(%q) = %v, the grammar says %v", v, ok, m != nil)
		}
		if ok && id != m[1] {
			t.Fatalf("parseKey(%q) id = %q, want %q", v, id, m[1])
		}
	})
}

func TestNewKeysHaveTheGrammar(t *testing.T) {
	seen := make(map[string]bool)
	for range 200 {
		id := newKeyID()
		k := newKey(id)
		got, ok := parseKey(k)
		require.True(t, ok, "a new key does not parse")
		require.Equal(t, id, got)
		require.False(t, seen[k], "a key was issued twice")
		seen[k] = true
	}
}

// newAPIRelay builds a relay with the HTTP API and no targets.
func newAPIRelay(t *testing.T, api APIOptions) *Relay {
	t.Helper()
	if api.IngressURL == "" {
		api.IngressURL = "https://relay.example/mono/hook"
	}
	r, err := New(Options{Accounts: []string{"jar"}, API: &api})
	require.NoError(t, err)

	return r
}

func TestIssueKeyKeepsOnlyItsDigest(t *testing.T) {
	r := newAPIRelay(t, APIOptions{})
	ctx := context.Background()
	expires := time.Now().Add(time.Hour)
	issued, err := r.IssueKey(ctx, KeyRequest{
		Name:      "family bot",
		Scope:     Filter{Accounts: []string{"jar-1"}, Direction: Credit},
		ExpiresAt: expires,
	})
	require.NoError(t, err)

	id, ok := parseKey(issued.Key.Reveal())
	require.True(t, ok)
	assert.Equal(t, id, issued.Info.ID)
	assert.Equal(t, "family bot", issued.Info.Name)
	assert.Equal(t, 1, issued.Info.MaxTargets, "MaxTargets 0 means 1")
	assert.Equal(t, expires.Unix(), issued.Info.ExpiresAt.Unix())
	assert.True(t, issued.Info.LastUsedAt.IsZero())

	r.api.mu.RLock()
	k := r.api.keys[id]
	r.api.mu.RUnlock()
	require.NotNil(t, k)
	assert.Equal(t, sha256.Sum256([]byte(issued.Key.Reveal())), k.digest)
	assert.NotContains(t, fmt.Sprintf("%#v", k.meta), issued.Key.Reveal())

	keys, err := r.Keys()
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, issued.Info.ID, keys[0].ID)
}

func TestKeyMethodsRefuseWhatTheProtocolRefuses(t *testing.T) {
	r := newAPIRelay(t, APIOptions{MaxKeys: 1})
	ctx := context.Background()

	_, err := r.IssueKey(ctx, KeyRequest{Scope: Filter{Accounts: []string{}}})
	require.ErrorIs(t, err, ErrInvalidKeyRequest)
	require.ErrorIs(t, err, errBadFilter)

	_, err = r.IssueKey(ctx, KeyRequest{MaxTargets: -1})
	require.ErrorIs(t, err, ErrInvalidKeyRequest)

	_, err = r.IssueKey(ctx, KeyRequest{ExpiresAt: time.Now().Add(-time.Second)})
	require.ErrorIs(t, err, ErrInvalidKeyRequest)

	issued, err := r.IssueKey(ctx, KeyRequest{})
	require.NoError(t, err)
	_, err = r.IssueKey(ctx, KeyRequest{})
	require.ErrorIs(t, err, ErrTooManyKeys)

	_, err = r.UpdateKey(ctx, "aaaaaaaaaa", KeyUpdate{})
	require.ErrorIs(t, err, ErrKeyNotFound)
	_, err = r.UpdateKey(ctx, issued.Info.ID, KeyUpdate{MaxTargets: ptr(0)})
	require.ErrorIs(t, err, ErrInvalidKeyRequest)
	require.ErrorIs(t, r.RevokeKey(ctx, "aaaaaaaaaa"), ErrKeyNotFound)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = r.IssueKey(cancelled, KeyRequest{})
	require.ErrorIs(t, err, context.Canceled)

	plain, err := New(Options{})
	require.NoError(t, err)
	_, err = plain.IssueKey(ctx, KeyRequest{})
	require.ErrorIs(t, err, ErrNoAPI)
	_, err = plain.Keys()
	require.ErrorIs(t, err, ErrNoAPI)
	_, err = plain.UpdateKey(ctx, "aaaaaaaaaa", KeyUpdate{})
	require.ErrorIs(t, err, ErrNoAPI)
	require.ErrorIs(t, plain.RevokeKey(ctx, "aaaaaaaaaa"), ErrNoAPI)
}

func TestUpdateAndRevokeKey(t *testing.T) {
	r := newAPIRelay(t, APIOptions{})
	ctx := context.Background()
	issued, err := r.IssueKey(ctx, KeyRequest{Name: "bot", ExpiresAt: time.Now().Add(time.Hour)})
	require.NoError(t, err)

	scope := Filter{Direction: Debit}
	info, err := r.UpdateKey(ctx, issued.Info.ID, KeyUpdate{
		Name: ptr("renamed"), Scope: &scope, MaxTargets: ptr(3), ExpiresAt: ptr(time.Time{}),
	})
	require.NoError(t, err)
	assert.Equal(t, "renamed", info.Name)
	assert.Equal(t, scope, info.Scope)
	assert.Equal(t, 3, info.MaxTargets)
	assert.True(t, info.ExpiresAt.IsZero(), "a pointer to the zero time removes the expiry")

	// The key still works after the change.
	cred, aerr := r.api.recognize(ctx, []string{issued.Key.Reveal()}, false)
	require.Nil(t, aerr)
	assert.Equal(t, "renamed", cred.key.Name)

	require.NoError(t, r.RevokeKey(ctx, issued.Info.ID))
	_, aerr = r.api.recognize(ctx, []string{issued.Key.Reveal()}, false)
	assert.Equal(t, errForbidden, aerr)
}

func TestKeyTypesMaskSecrets(t *testing.T) {
	r := newAPIRelay(t, APIOptions{})
	issued, err := r.IssueKey(context.Background(), KeyRequest{
		Name:  "Олена's bot",
		Scope: Filter{Accounts: []string{"jar-secret-id"}},
	})
	require.NoError(t, err)
	key := issued.Key.Reveal()

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	logger.Info("issued", "issued", issued, "key", issued.Key)
	logger.Info("request", "request", KeyRequest{Name: "Олена's bot", Scope: issued.Info.Scope})
	logger.Info("update", "update", KeyUpdate{Name: ptr("Олена's bot")})
	jsonLogs := new(bytes.Buffer)
	slog.New(slog.NewJSONHandler(jsonLogs, nil)).Info("issued", "issued", issued)

	printed := fmt.Sprintf("%v %+v %#v %s %v", issued, issued, issued, issued.Key, issued.Info)
	// In an unexported field fmt cannot call Format and prints the
	// fields: the key, behind a pointer, shows as an address.
	type holder struct {
		issued IssuedKey
		secret Secret
	}
	unexported := fmt.Sprintf("%+v %#v", holder{issued, issued.Key}, holder{issued, issued.Key})
	assert.NotContains(t, unexported, key)
	assert.NotContains(t, unexported, key[len(keyPrefix)+keyIDLen+1:])

	for name, out := range map[string]string{"text log": logs.String(), "json log": jsonLogs.String(), "fmt": printed} {
		assert.NotContains(t, out, key, name)
		assert.NotContains(t, out, key[len(keyPrefix)+keyIDLen+1:], name)
		assert.NotContains(t, out, "Олена", name)
		assert.NotContains(t, out, "jar-secret-id", name)
	}
	assert.Contains(t, logs.String(), issued.Info.ID, "the key id is not secret")
	assert.Equal(t, "***", NewSecret("x").String())
	assert.Empty(t, Secret{}.String(), "an empty secret stays visible as empty")
	assert.Empty(t, Secret{}.Reveal())
}

func TestKeyErrorsDoNotQuoteValues(t *testing.T) {
	r := newAPIRelay(t, APIOptions{})
	_, err := r.IssueKey(context.Background(), KeyRequest{
		Name:  "secret name",
		Scope: Filter{Accounts: []string{"acc-1"}, MinAmount: ptr[int64](5), MaxAmount: ptr[int64](1)},
	})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret name")
	assert.NotContains(t, err.Error(), "acc-1")
	assert.True(t, errors.Is(err, ErrInvalidKeyRequest))
}

func TestExpiredKeyIsGoneLikeARevokedOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "relay.json")
		r, err := stateRelay(t, path, nil)
		require.NoError(t, err)
		r.api.maxKeys = 1
		ctx := context.Background()
		old, err := r.IssueKey(ctx, KeyRequest{ExpiresAt: time.Now().Add(time.Minute)})
		require.NoError(t, err)

		time.Sleep(time.Minute)
		keys, err := r.Keys()
		require.NoError(t, err)
		assert.Empty(t, keys, "an expired key is not listed")
		_, err = r.UpdateKey(ctx, old.Info.ID, KeyUpdate{ExpiresAt: ptr(time.Time{})})
		require.ErrorIs(t, err, ErrKeyNotFound, "an expired key cannot be changed back to life")
		require.ErrorIs(t, r.RevokeKey(ctx, old.Info.ID), ErrKeyNotFound)
		rec := call(t, r.APIHandler(), http.MethodPatch, "/relay/v1/keys/"+old.Info.ID, adminSecret, `{"expiresAt":null}`)
		assert.Equal(t, http.StatusNotFound, rec.Code)

		fresh, err := r.IssueKey(ctx, KeyRequest{})
		require.NoError(t, err, "an expired key does not count toward MaxKeys")
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.NotContains(t, string(data), old.Info.ID, "the next write drops the expired key")
		assert.Contains(t, string(data), fresh.Info.ID)
	})
}

func TestExpiredKeysAreDroppedAtLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	content := `{"version":1,"keys":[{"id":"abcdefgh23","sha256":"` + strings.Repeat("ab", sha256.Size) +
		`","maxTargets":1,"expiresAt":1,"createdAt":0}]}`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	r, err := stateRelay(t, path, nil)
	require.NoError(t, err)
	r.api.mu.RLock()
	defer r.api.mu.RUnlock()
	assert.Empty(t, r.api.keys)
}
