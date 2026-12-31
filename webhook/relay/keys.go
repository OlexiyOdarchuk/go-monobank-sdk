package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// A relay key is "mrk_" + id + "_" + secret: the id is 10 characters of
// [a-z2-7], the secret 43 characters of [A-Za-z0-9_-] (32 random bytes,
// unpadded base64url), 58 in all. It is parsed by position, never split
// on "_": the secret may contain one.
const (
	keyPrefix     = "mrk_"
	keyIDLen      = 10
	keySecretLen  = 43
	keyLen        = len(keyPrefix) + keyIDLen + 1 + keySecretLen
	keyIDAlphabet = "abcdefghijklmnopqrstuvwxyz234567"
	keySecretSize = 32

	// defaultMaxKeys is how many keys a relay holds unless
	// APIOptions.MaxKeys says otherwise.
	defaultMaxKeys = 256
	// maxKeyTargets bounds KeyRequest.MaxTargets so it fits any int.
	maxKeyTargets = math.MaxInt32
	// maxKeyName bounds KeyRequest.Name, in bytes.
	maxKeyName = 256
	// maxExpiry is 9999-12-30T22:00:00Z in unix seconds: the latest whole
	// second that both this SDK and monobank-rs can hold. It has a type
	// because it does not fit the int of a 32-bit platform.
	maxExpiry int64 = 253402207200
)

// Errors of the key methods.
var (
	// ErrNoAPI indicates a key method called on a relay built without
	// [Options.API].
	ErrNoAPI = errors.New("relay: the HTTP API is not configured")
	// ErrKeyNotFound indicates a key id the relay does not hold.
	ErrKeyNotFound = errors.New("relay: no such key")
	// ErrInvalidKeyRequest indicates a [KeyRequest] or [KeyUpdate] the
	// relay refuses. For a scope that does not pass [Filter.Validate] the
	// error wraps that error too.
	ErrInvalidKeyRequest = errors.New("relay: invalid key request")
	// ErrTooManyKeys indicates that the relay already holds
	// [APIOptions.MaxKeys] keys.
	ErrTooManyKeys = errors.New("relay: the relay holds as many keys as it may")
)

// parseKey returns the id of v when v has the relay-key form.
func parseKey(v string) (id string, ok bool) {
	if len(v) != keyLen || !strings.HasPrefix(v, keyPrefix) || v[len(keyPrefix)+keyIDLen] != '_' {
		return "", false
	}
	id = v[len(keyPrefix) : len(keyPrefix)+keyIDLen]
	if !validKeyID(id) {
		return "", false
	}
	for i := len(keyPrefix) + keyIDLen + 1; i < keyLen; i++ {
		c := v[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-') {
			return "", false
		}
	}

	return id, true
}

// validKeyID reports whether id is 10 characters of [a-z2-7].
func validKeyID(id string) bool {
	if len(id) != keyIDLen {
		return false
	}
	for i := range len(id) {
		if strings.IndexByte(keyIDAlphabet, id[i]) < 0 {
			return false
		}
	}

	return true
}

// newKeyID returns a random id: 10 characters of a 32-letter alphabet,
// each from 5 random bits.
func newKeyID() string {
	var b [keyIDLen]byte
	// crypto/rand.Read does not return an error: it ends the program when
	// the system's source fails.
	_, _ = rand.Read(b[:])
	for i := range b {
		b[i] = keyIDAlphabet[b[i]&31]
	}

	return string(b[:])
}

// newKey returns a new relay key with the given id: 256 random bits
// after the id.
func newKey(id string) string {
	var b [keySecretSize]byte
	_, _ = rand.Read(b[:])

	return keyPrefix + id + "_" + base64.RawURLEncoding.EncodeToString(b[:])
}

// KeyRequest describes a relay key to issue with [Relay.IssueKey] or
// POST /relay/v1/keys.
//
// [KeyRequest.LogValue] and [KeyRequest.Format] mask the name and the
// account ids of the scope.
type KeyRequest struct {
	// Name is free text for people, such as the program the key is for.
	// At most 256 bytes of valid UTF-8. The relay never logs it;
	// client-info of the key shows it.
	Name string
	// Scope is the most the key's programs may ever receive: every
	// target registered with the key gets only events that pass both
	// Scope and the target's own filter, and a pull with the key gets only
	// events that pass Scope. The zero Filter passes all.
	Scope Filter
	// MaxTargets is how many targets the key may register; 0 means 1.
	MaxTargets int
	// ExpiresAt is when the key stops working; the zero time means never.
	// It is kept in whole seconds, and must be in the future and no later
	// than 253402207200 unix seconds (9999-12-30T22:00:00Z); a later one in
	// [APIOptions.StateFile] is read as that. An expired key is then treated
	// as revoked: it is removed, and cannot be changed back.
	ExpiresAt time.Time
}

// LogValue implements [slog.LogValuer]: the name masked, the scope as
// [Filter.LogValue] shows it.
func (k KeyRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("name", redact.Secret(k.Name)),
		slog.Any("scope", k.Scope),
		slog.Int("maxTargets", k.MaxTargets),
		slog.Time("expiresAt", k.ExpiresAt),
	)
}

// Format prints, for every verb, the masked view that
// [KeyRequest.LogValue] gives slog.
func (k KeyRequest) Format(s fmt.State, verb rune) { redact.Format(s, verb, k.LogValue()) }

// KeyUpdate changes a relay key with [Relay.UpdateKey] or PATCH
// /relay/v1/keys/<id>. A nil field is left as it is.
//
// [KeyUpdate.LogValue] and [KeyUpdate.Format] mask the name and the
// account ids of the scope.
type KeyUpdate struct {
	Name       *string
	Scope      *Filter
	MaxTargets *int
	// ExpiresAt sets when the key stops working; a pointer to the zero
	// time removes the expiry. The bounds are those of [KeyRequest].
	ExpiresAt *time.Time
}

// LogValue implements [slog.LogValuer]: the fields that are set, the
// name masked.
func (u KeyUpdate) LogValue() slog.Value {
	var attrs []slog.Attr
	if u.Name != nil {
		attrs = append(attrs, slog.String("name", redact.Secret(*u.Name)))
	}
	if u.Scope != nil {
		attrs = append(attrs, slog.Any("scope", *u.Scope))
	}
	if u.MaxTargets != nil {
		attrs = append(attrs, slog.Int("maxTargets", *u.MaxTargets))
	}
	if u.ExpiresAt != nil {
		attrs = append(attrs, slog.Time("expiresAt", *u.ExpiresAt))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [KeyUpdate.LogValue] gives slog.
func (u KeyUpdate) Format(s fmt.State, verb rune) { redact.Format(s, verb, u.LogValue()) }

// KeyInfo describes a relay key without its secret, which the relay does
// not keep: it stores the key's SHA-256 only.
//
// [KeyInfo.LogValue] and [KeyInfo.Format] mask the name and the account
// ids of the scope.
type KeyInfo struct {
	// ID is the key's id: the part of the key after "mrk_", 10
	// characters. It is not secret.
	ID         string
	Name       string
	Scope      Filter
	MaxTargets int
	// ExpiresAt is the zero time for a key that does not expire.
	ExpiresAt time.Time
	CreatedAt time.Time
	// LastUsedAt is when the key was last accepted, the zero time if
	// never. In the state file it is saved with the next change of a key,
	// so after a restart it may be older than the last use.
	LastUsedAt time.Time
}

// LogValue implements [slog.LogValuer]: the id, the name masked, the
// scope as [Filter.LogValue] shows it, and the rest.
func (k KeyInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", k.ID),
		slog.String("name", redact.Secret(k.Name)),
		slog.Any("scope", k.Scope),
		slog.Int("maxTargets", k.MaxTargets),
		slog.Time("expiresAt", k.ExpiresAt),
		slog.Time("createdAt", k.CreatedAt),
		slog.Time("lastUsedAt", k.LastUsedAt),
	)
}

// Format prints, for every verb, the masked view that [KeyInfo.LogValue]
// gives slog.
func (k KeyInfo) Format(s fmt.State, verb rune) { redact.Format(s, verb, k.LogValue()) }

// IssuedKey is a key just issued by [Relay.IssueKey]. Key is shown only
// here: the relay keeps its SHA-256, and cannot show it again.
//
// [IssuedKey.LogValue] and [IssuedKey.Format] print the key as ***.
type IssuedKey struct {
	Info KeyInfo
	// Key is the relay key the program sends as X-Token.
	Key Secret
}

// LogValue implements [slog.LogValuer]: Info as [KeyInfo.LogValue] shows
// it, and the key masked.
func (k IssuedKey) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Any("info", k.Info),
		slog.Any("key", k.Key),
	)
}

// Format prints, for every verb, the masked view that
// [IssuedKey.LogValue] gives slog.
func (k IssuedKey) Format(s fmt.State, verb rune) { redact.Format(s, verb, k.LogValue()) }

// apiKey is a key as the relay holds it. Its fields other than lastUsed
// are guarded by api.mu.
type apiKey struct {
	id        string
	digest    [sha256.Size]byte
	createdAt time.Time
	meta      keyMeta
	// lastUsed is unix seconds, 0 for never. Atomic: it is set by
	// requests that only read-hold api.mu.
	lastUsed atomic.Int64
}

// keyMeta is what KeyUpdate may change.
type keyMeta struct {
	name       string
	scope      Filter
	maxTargets int
	expiresAt  time.Time // zero: never
}

func (k *apiKey) info() KeyInfo {
	var lastUsed time.Time
	if s := k.lastUsed.Load(); s != 0 {
		lastUsed = time.Unix(s, 0)
	}

	return KeyInfo{
		ID:         k.id,
		Name:       k.meta.name,
		Scope:      cloneFilter(k.meta.scope),
		MaxTargets: k.meta.maxTargets,
		ExpiresAt:  k.meta.expiresAt,
		CreatedAt:  k.createdAt,
		LastUsedAt: lastUsed,
	}
}

func (k *apiKey) expired(now time.Time) bool {
	return !k.meta.expiresAt.IsZero() && !now.Before(k.meta.expiresAt)
}

// dropExpired forgets the keys that have expired, and their targets: an
// expired key is as good as revoked, so it cannot be changed back to life,
// and it does not count toward MaxKeys. The state file loses them at its
// next write. a.changing is held, so a key whose expiry is just being
// changed is not dropped, and a.mu for writing. Between changes the worker
// of a target does it for its key: see dropExpiredKey.
func (a *api) dropExpired(now time.Time) {
	for id, k := range a.keys {
		if k.expired(now) {
			delete(a.keys, id)
			a.forgetTargets(id)
		}
	}
}

// seconds drops the fraction of a second: times go over the wire and
// into the state file as unix seconds. The zero time stays zero.
func seconds(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}

	return time.Unix(t.Unix(), 0)
}

func checkName(s string) error {
	if len(s) > maxKeyName || !utf8.ValidString(s) {
		return fmt.Errorf("%w: name must be at most %d bytes of valid UTF-8", ErrInvalidKeyRequest, maxKeyName)
	}

	return nil
}

func checkMaxTargets(n int) error {
	if n < 1 || n > maxKeyTargets {
		return fmt.Errorf("%w: maxTargets must be from 1 to %d", ErrInvalidKeyRequest, maxKeyTargets)
	}

	return nil
}

func checkExpiry(t, now time.Time) error {
	if t.IsZero() {
		return nil
	}
	// First, because After is wrong for seconds near the end of int64.
	if t.Unix() > maxExpiry {
		return fmt.Errorf("%w: expiresAt must be at most %d", ErrInvalidKeyRequest, maxExpiry)
	}
	if !t.After(now) {
		return fmt.Errorf("%w: expiresAt must be in the future", ErrInvalidKeyRequest)
	}

	return nil
}

func checkScopeFilter(f *Filter) error {
	if err := f.Validate(); err != nil {
		return fmt.Errorf("%w: scope: %w", ErrInvalidKeyRequest, err)
	}

	return nil
}

// IssueKey issues a relay key and saves it in [APIOptions.StateFile]
// when one is set. The key in the result is shown only here.
//
// It fails with [ErrNoAPI] without Options.API, with
// [ErrInvalidKeyRequest] for a request it refuses, with [ErrTooManyKeys]
// when the relay holds [APIOptions.MaxKeys] keys, and with the error of
// the state file, then holding no new key.
func (r *Relay) IssueKey(ctx context.Context, req KeyRequest) (IssuedKey, error) {
	a := r.api
	if a == nil {
		return IssuedKey{}, ErrNoAPI
	}
	if err := nilctx.Err(ctx); err != nil {
		return IssuedKey{}, err
	}
	if err := checkName(req.Name); err != nil {
		return IssuedKey{}, err
	}
	maxTargets := req.MaxTargets
	if maxTargets == 0 {
		maxTargets = 1
	}
	if err := checkMaxTargets(maxTargets); err != nil {
		return IssuedKey{}, err
	}
	if err := checkScopeFilter(&req.Scope); err != nil {
		return IssuedKey{}, err
	}
	now := time.Now()
	expiresAt := seconds(req.ExpiresAt)
	if err := checkExpiry(expiresAt, now); err != nil {
		return IssuedKey{}, err
	}

	if err := a.startChange(ctx); err != nil {
		return IssuedKey{}, err
	}
	defer a.unlockChanges()
	a.mu.Lock()
	a.dropExpired(time.Now())
	full := len(a.keys) >= a.maxKeys
	id := newKeyID()
	for a.keys[id] != nil || a.revoked[id] != nil {
		id = newKeyID()
	}
	a.mu.Unlock()
	if full {
		return IssuedKey{}, ErrTooManyKeys
	}
	key := newKey(id)
	k := &apiKey{
		id:        id,
		digest:    sha256.Sum256([]byte(key)),
		createdAt: seconds(now),
		meta: keyMeta{
			name:       req.Name,
			scope:      cloneFilter(req.Scope),
			maxTargets: maxTargets,
			expiresAt:  expiresAt,
		},
	}
	info := k.info()
	if err := a.save(k, a.targets); err != nil {
		return IssuedKey{}, err
	}
	a.mu.Lock()
	a.keys[id] = k
	a.mu.Unlock()

	return IssuedKey{Info: info, Key: NewSecret(key)}, nil
}

// Keys returns the keys the relay holds, without their secrets, oldest
// first; expired keys are left out, as revoked ones are. It fails only
// with [ErrNoAPI].
func (r *Relay) Keys() ([]KeyInfo, error) {
	a := r.api
	if a == nil {
		return nil, ErrNoAPI
	}
	now := time.Now()
	a.mu.RLock()
	out := make([]KeyInfo, 0, len(a.keys))
	for _, k := range a.keys {
		if !k.expired(now) {
			out = append(out, k.info())
		}
	}
	a.mu.RUnlock()
	slices.SortFunc(out, func(x, y KeyInfo) int {
		if c := x.CreatedAt.Compare(y.CreatedAt); c != 0 {
			return c
		}

		return strings.Compare(x.ID, y.ID)
	})

	return out, nil
}

// UpdateKey changes the key with the given id without reissuing it, and
// saves the change in the state file. The key keeps working as before.
// An expired key is gone, as a revoked one is: [ErrKeyNotFound].
//
// It fails with [ErrNoAPI], [ErrKeyNotFound], [ErrInvalidKeyRequest],
// [webhook.ErrShuttingDown] once Shutdown was called, or the error of the state
// file, then leaving the key unchanged.
func (r *Relay) UpdateKey(ctx context.Context, id string, u KeyUpdate) (KeyInfo, error) {
	a := r.api
	if a == nil {
		return KeyInfo{}, ErrNoAPI
	}
	if err := nilctx.Err(ctx); err != nil {
		return KeyInfo{}, err
	}
	if u.Name != nil {
		if err := checkName(*u.Name); err != nil {
			return KeyInfo{}, err
		}
	}
	if u.MaxTargets != nil {
		if err := checkMaxTargets(*u.MaxTargets); err != nil {
			return KeyInfo{}, err
		}
	}
	if u.Scope != nil {
		if err := checkScopeFilter(u.Scope); err != nil {
			return KeyInfo{}, err
		}
	}
	var expiresAt time.Time
	if u.ExpiresAt != nil {
		expiresAt = seconds(*u.ExpiresAt)
		if err := checkExpiry(expiresAt, time.Now()); err != nil {
			return KeyInfo{}, err
		}
	}

	if err := a.startChange(ctx); err != nil {
		return KeyInfo{}, err
	}
	defer a.unlockChanges()
	a.mu.Lock()
	a.dropExpired(time.Now())
	k := a.keys[id]
	if k == nil {
		a.mu.Unlock()

		return KeyInfo{}, ErrKeyNotFound
	}
	if u.MaxTargets != nil && *u.MaxTargets < a.slotsUsed(id) {
		a.mu.Unlock()

		return KeyInfo{}, fmt.Errorf("%w: maxTargets is less than the targets the key has; remove some first",
			ErrInvalidKeyRequest)
	}
	changed := &apiKey{id: k.id, digest: k.digest, createdAt: k.createdAt, meta: k.meta}
	changed.lastUsed.Store(k.lastUsed.Load())
	a.mu.Unlock()
	if u.Name != nil {
		changed.meta.name = *u.Name
	}
	if u.Scope != nil {
		changed.meta.scope = cloneFilter(*u.Scope)
	}
	if u.MaxTargets != nil {
		changed.meta.maxTargets = *u.MaxTargets
	}
	if u.ExpiresAt != nil {
		changed.meta.expiresAt = expiresAt
	}
	if err := a.save(changed, a.targets); err != nil {
		return KeyInfo{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// Also when the key was revoked meanwhile and is not in a.keys: if
	// that cannot be saved, the key comes back as the file has it.
	k.meta = changed.meta

	return k.info(), nil
}

// RevokeKey removes the key with the given id: from then on it is
// refused and its targets get nothing, at once, even while the state file
// is being written. The change is then saved in the state file, whether or
// not ctx has ended, and the key's targets are removed with their queued
// deliveries, one report to [Options.OnError] for each queue. A pull of
// the key that waits then ends with 403 (with 204 if its own wait ends
// before the save), and the events waiting to be pulled are dropped and
// reported to [Options.OnError].
//
// It fails with [ErrNoAPI], [ErrKeyNotFound], [webhook.ErrShuttingDown]
// once Shutdown was called, or the error of the state file; then the key
// works again, with its targets, as the file still has it. During
// the write, matching events queue under the usual limits, and are sent
// only if it fails. Deliveries already being sent may finish.
func (r *Relay) RevokeKey(ctx context.Context, id string) error {
	a := r.api
	if a == nil {
		return ErrNoAPI
	}
	if err := nilctx.Err(ctx); err != nil {
		return err
	}
	a.mu.Lock()
	// Nothing would be saved: the key and its deliveries are not
	// interrupted for it. Asked again below, once it is this change's turn.
	if a.stopping() {
		a.mu.Unlock()

		return webhook.ErrShuttingDown
	}
	k := a.keys[id]
	if k == nil {
		a.mu.Unlock()

		return ErrKeyNotFound
	}
	// An expired key is removed too, not left to dropExpired: a change of
	// its expiry may be on its way to the file.
	expired := k.expired(time.Now())
	delete(a.keys, id)
	a.revoked[id] = k
	for _, g := range a.targets {
		if g.owner == id {
			g.target.hold()
		}
	}
	a.mu.Unlock()

	if err := a.lockChanges(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	defer a.unlockChanges()
	// A successful save (including another writer's) has already
	// forgotten this key. Otherwise restore it even if the store panics.
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.revoked[id] != k {
			return
		}
		delete(a.revoked, id)
		a.keys[id] = k
		for _, g := range a.targets {
			if g.owner == id {
				g.target.release()
			}
		}
		a.mail.resume(id)
	}()
	a.mu.Lock()
	a.dropExpired(time.Now())
	unsaved := a.revoked[id] != nil // else another change's write saved it
	a.mu.Unlock()
	if unsaved {
		err := webhook.ErrShuttingDown
		if !a.stopping() {
			err = a.save(nil, a.targets)
		}
		if err != nil {
			return err
		}
	}
	if expired {
		return ErrKeyNotFound
	}

	return nil
}
