package relay

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Registrations are immutable snapshots under api.mu. Changing a filter
// keeps the worker and its counters. Replacing a URL gets a new worker.
type registration struct {
	revision uint64 // protects an intervening edit from adoption rollback
	*target
	id, owner    string
	slot, paused bool
	created      time.Time
	rule         Filter
}

func register(t *target, owner string, slot bool) registration {
	var b [10]byte
	rand.Read(b[:])
	return registration{target: t, id: strings.ToLower(base32.StdEncoding.EncodeToString(b[:])), owner: owner, slot: slot, created: time.Now(), rule: t.filter}
}

func (a *api) live(g registration) bool {
	if !validKeyID(g.owner) {
		return true
	}
	k := a.keys[g.owner]
	return k != nil && !k.expired(time.Now())
}

func (a *api) slotCount(owner string) int {
	n := 0
	for _, g := range a.targets {
		if g.owner == owner && g.slot {
			n++
		}
	}
	return n
}

func (r *Relay) activeTargets() []*target {
	a := r.api
	if a == nil {
		return r.targets
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dropExpired(time.Now())
	out := make([]*target, 0, len(a.targets))
	for _, g := range a.targets {
		if a.live(g) {
			out = append(out, g.target)
		}
	}
	return out
}

// Recheck before each attempt. A retry may outlive a key or a grant.
func (r *Relay) accepts(t *target, e *event) bool {
	a := r.api
	if a == nil {
		return t.filter.matches(e)
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, g := range a.targets {
		if g.target != t {
			continue
		}
		if g.paused || !a.live(g) || !g.rule.matches(e) {
			return false
		}
		k := a.keys[g.owner]
		return k == nil || k.meta.scope.matches(e)
	}
	return false
}

func (t *target) stopQueue(retire bool) {
	t.mu.Lock()
	t.retired = retire
	t.paused = true
	t.dropped += uint64(len(t.waiting))
	t.waiting = nil
	t.mu.Unlock()
	t.signal()
}

func (a *api) forgetOwner(id string) {
	a.targets = slices.DeleteFunc(a.targets, func(g registration) bool {
		if g.owner != id {
			return false
		}
		g.stopQueue(true)
		return true
	})
}

// Publish only after a successful save. Never hold the registry lock
// during file I/O. The lock order is saveMu, mu, then the worker lock.
func (a *api) changeTargets(edit func(*[]registration) *apiError) error {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	a.dropExpired(time.Now())
	next := slices.Clone(a.targets)
	if e := edit(&next); e != nil {
		a.mu.Unlock()
		return e
	}
	if a.stateFile != "" {
		data, gen, err := a.snapshot(next)
		a.mu.Unlock()
		if err != nil {
			return err
		}
		if err = a.write(a.stateFile, data); err != nil {
			return err
		}
		a.savedGen = gen
		a.mu.Lock()
	}
	defer a.mu.Unlock()
	for _, g := range a.targets {
		if !slices.ContainsFunc(next, func(n registration) bool { return n.target == g.target }) {
			g.stopQueue(true)
		}
	}
	a.targets = slices.DeleteFunc(next, func(g registration) bool { return g.retired })
	for _, g := range a.targets {
		if g.paused != g.target.paused {
			if g.paused {
				g.stopQueue(false)
			} else {
				g.mu.Lock()
				g.target.paused = false
				g.mu.Unlock()
			}
		}
	}
	a.dropExpired(time.Now())
	return nil
}

func (r *Relay) removeFailing(t *target) {
	removed := false
	err := r.api.changeTargets(func(gs *[]registration) *apiError {
		for i, g := range *gs {
			if g.target != t {
				continue
			}
			t.mu.Lock()
			stale := !t.failingSince.IsZero() && time.Since(t.failingSince) > r.api.failureTTL
			t.mu.Unlock()
			if stale {
				*gs = slices.Delete(*gs, i, i+1)
				removed = true
			}
			break
		}
		return nil
	})
	if err != nil {
		r.reportError(err)
	} else if removed {
		r.reportError(fmt.Errorf("relay: removed repeatedly failing target at %s", t.host))
	}
}

type storedTarget struct {
	ID           string `json:"id"`
	URL          string `json:"url"`
	Owner        string `json:"owner"`
	Filter       Filter `json:"filter"`
	Paused       bool   `json:"paused"`
	Slot         bool   `json:"slot,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	LastSuccess  *int64 `json:"lastSuccessAt"`
	FailingSince *int64 `json:"failingSince"`
}

func (s storedTarget) LogValue() slog.Value {
	return slog.GroupValue(slog.String("url", redact.URL(s.URL)))
}
func (s storedTarget) Format(f fmt.State, v rune) { redact.Format(f, v, s.LogValue()) }

func (g registration) stored() storedTarget {
	g.mu.Lock()
	defer g.mu.Unlock()
	return storedTarget{ID: g.id, URL: g.url, Owner: g.owner, Filter: g.rule, Paused: g.paused, Slot: g.slot, CreatedAt: g.created.Unix(), LastSuccess: unixPtr(g.lastSuccess), FailingSince: unixPtr(g.failingSince)}
}

func (a *api) restoreTargets(rows []storedTarget, keys map[string]*apiKey) error {
	seen := map[string]bool{}
	for i, s := range rows {
		invalid := fmt.Errorf("%w: invalid target %d", errState, i)
		if len(s.ID) != 16 || strings.Trim(s.ID, keyIDAlphabet) != "" || seen[s.ID] {
			return invalid
		}
		seen[s.ID] = true
		limit := a.maxTargets
		switch s.Owner {
		case "admin":
		case "account":
			limit = 1
		case "adopted":
			if s.Slot {
				return invalid
			}
		default:
			k := keys[s.Owner]
			if k == nil || !s.Slot {
				return invalid
			}
			if k.expired(time.Now()) {
				continue
			}
			limit = k.meta.maxTargets
		}
		if s.Slot && a.slotCount(s.Owner) >= limit {
			return invalid
		}
		t, e := a.dynamic(s.Owner, s.URL)
		if e != nil {
			return invalid
		}
		u, _ := url.Parse(s.URL)
		for _, g := range a.targets {
			if g.owner == s.Owner && g.slot == s.Slot && sameURL(u, g.url) {
				return invalid
			}
		}
		t.paused = s.Paused
		t.lastSuccess, t.failingSince = fromUnixPtr(s.LastSuccess), fromUnixPtr(s.FailingSince)
		a.targets = append(a.targets, registration{target: t, id: s.ID, owner: s.Owner, slot: s.Slot, paused: s.Paused, created: time.Unix(s.CreatedAt, 0), rule: s.Filter})
	}
	return nil
}
