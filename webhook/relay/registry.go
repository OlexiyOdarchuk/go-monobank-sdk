package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Owners of targets other than a relay key, whose id is the owner then.
// None of them has the form of a key id.
const (
	ownerAccount = "account"
	ownerAdmin   = "admin"
	ownerAdopted = "adopted"
	ownerStatic  = "static"
)

const (
	// targetIDLen is the length of a target's id: 80 bits in base32.
	targetIDLen = 16
	// defaultMaxTargets and defaultFailureTTL are APIOptions.MaxTargets
	// and FailureTTL unless they say otherwise.
	defaultMaxTargets = 256
	defaultFailureTTL = 24 * time.Hour
)

// registration is a target with what the API may change about it. The
// list of them in api.targets is replaced or edited only while
// api.changing is held, under api.mu. The target it points to is the
// queue: an edit keeps it, another URL gets a new one.
type registration struct {
	target *target
	owner  string
	// slot is whether the target takes one of its owner's slots: it was
	// registered with POST /personal/webhook.
	slot   bool
	paused bool // by its owner
	// heldBack pauses a target of the state file that the options no longer
	// allow, until it is allowed and then unpaused or registered again. The
	// file keeps paused as it was, so options that allow the target again
	// bring it back at the next start.
	heldBack bool
	created  time.Time
	// filter is the target's own; a key's scope applies as well.
	filter Filter
	// revision counts edits, so that undoing an adoption leaves a target
	// edited meanwhile alone.
	revision uint64
	// recovered is set by a change after which failures count anew: the
	// target answered a validation GET, or is no longer paused. Publishing
	// the change clears it.
	recovered bool
}

// off reports whether g gets no events.
func (g *registration) off() bool { return g.paused || g.heldBack }

// LogValue implements [slog.LogValuer]: the target's host, never the rest
// of its URL.
func (g registration) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", g.target.id),
		slog.String("host", g.target.host),
		slog.String("owner", g.owner),
		slog.Bool("slot", g.slot),
		slog.Bool("paused", g.off()),
		slog.Any("filter", g.filter),
	)
}

// Format prints, for every verb, the masked view that
// [registration.LogValue] gives slog.
func (g registration) Format(s fmt.State, verb rune) { redact.Format(s, verb, g.LogValue()) }

func encodeTargetID(b []byte) string {
	return strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

func newTargetID() string {
	var b [targetIDLen * 5 / 8]byte
	// crypto/rand.Read does not return an error.
	_, _ = rand.Read(b[:])

	return encodeTargetID(b[:])
}

// staticTargetID is the id of a target from code: the same after a
// restart. n tells targets with one URL apart.
func staticTargetID(rawURL string, n int) string {
	d := sha256.Sum256([]byte("static|" + strconv.Itoa(n) + "|" + rawURL))

	return encodeTargetID(d[:targetIDLen*5/8])
}

func validTargetID(id string) bool {
	return len(id) == targetIDLen && strings.Trim(id, keyIDAlphabet) == ""
}

// live reports whether g's owner still has access: its key is held and
// has not expired. a.mu is held.
func (a *api) live(g *registration, now time.Time) bool {
	if !validKeyID(g.owner) {
		return true
	}
	k := a.keys[g.owner]

	return k != nil && !k.expired(now)
}

// queueKey is the key id, also while its revocation is being saved: its
// events are still queued then. Access checks and new pulls use a.keys
// alone. a.mu is held.
func (a *api) queueKey(id string) *apiKey {
	if k := a.keys[id]; k != nil {
		return k
	}

	return a.revoked[id]
}

// passes reports whether the queue accepts e. a.mu is held.
func (a *api) passes(g *registration, e *event, now time.Time) bool {
	if g.off() || a.refusal(g, e) != "" {
		return false
	}
	k := a.queueKey(g.owner)

	return k == nil || !k.expired(now)
}

// refusal is why the filter of g or the scope of its key does not let e
// through, "" if they do. a.mu is held.
func (a *api) refusal(g *registration, e *event) string {
	if !g.filter.matches(e) {
		return whyFilter
	}
	if !validKeyID(g.owner) {
		return ""
	}
	if k := a.queueKey(g.owner); k == nil {
		return whyKeyGone
	} else if !k.meta.scope.matches(e) {
		return whyScope
	}

	return ""
}

// refusesMore reports whether t has a job, waiting or in flight, whose event
// it no longer gets for its filter or scope. a.mu and t.mu are held.
func (a *api) refusesMore(t *target) bool {
	for i := range a.targets {
		g := &a.targets[i]
		if g.target != t {
			continue
		}
		refused := func(j *job) bool { return a.refusal(g, &j.fwd.event) != "" }

		return slices.ContainsFunc(t.waiting, refused) ||
			slices.ContainsFunc(t.starting, refused) || slices.ContainsFunc(t.sending, refused)
	}

	return false
}

// slotsUsed is how many slots owner has taken. a.mu is held.
func (a *api) slotsUsed(owner string) int {
	n := 0
	for i := range a.targets {
		if a.targets[i].owner == owner && a.targets[i].slot {
			n++
		}
	}

	return n
}

// registrations returns the targets there are now. With live, those of a
// key that has expired or is being revoked are left out.
func (r *Relay) registrations(live bool) []registration {
	if r.api == nil {
		out := make([]registration, len(r.targets))
		for i, t := range r.targets {
			out[i] = registration{target: t, owner: ownerStatic, filter: t.filter}
		}

		return out
	}
	now := time.Now()
	a := r.api
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := slices.Clone(a.targets)
	if live {
		out = slices.DeleteFunc(out, func(g registration) bool { return !a.live(&g, now) })
	}

	return out
}

// choose returns the targets that get e, and apart from them those whose
// filter lets it through but whose Match has no answer in asked. With the
// API a.mu is held.
func (r *Relay) choose(e *event, asked matchAnswers, now time.Time) (wanted, unasked []*target) {
	add := func(t *target) {
		yes, known := asked[t]
		switch {
		case t.match == nil || yes:
			wanted = append(wanted, t)
		case !known:
			unasked = append(unasked, t)
		}
	}
	a := r.api
	if a == nil {
		for _, t := range r.targets {
			if t.filter.matches(e) {
				add(t)
			}
		}

		return wanted, unasked
	}
	for i := range a.targets {
		if a.passes(&a.targets[i], e, now) {
			add(a.targets[i].target)
		}
	}

	return wanted, unasked
}

// stillGets returns why t does not get e now, "" if it does: it is asked
// before each attempt, because a retry may be due after the key was revoked
// or the target changed. expired is whether t's key has expired; then t gets
// nothing. Both are one look: a change in between would lose the event.
func (r *Relay) stillGets(t *target, e *event) (refusal string, expired bool) {
	a := r.api
	if a == nil {
		return "", false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	for i := range a.targets {
		if a.targets[i].target == t {
			k := a.queueKey(a.targets[i].owner)

			return a.refusal(&a.targets[i], e), k != nil && k.expired(time.Now())
		}
	}

	// It closed under the hold of a.mu that took it out of the list, and
	// closing has counted the job, as it does when a target is paused.
	return whyRemoved, false
}

// keyOf returns the key t belongs to, also while its revocation is being
// saved; nil for a target without one. a.mu is held.
func (a *api) keyOf(t *target) *apiKey {
	for i := range a.targets {
		if a.targets[i].target == t {
			return a.queueKey(a.targets[i].owner)
		}
	}

	return nil
}

// keyExpired reports whether t belongs to a key that has expired.
func (r *Relay) keyExpired(t *target) bool {
	a := r.api
	if a == nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	k := a.keyOf(t)

	return k != nil && k.expired(time.Now())
}

// dropExpiredKey does what dropExpired does, for the key of t only: the
// worker of t reports it, and is not to wait for reports about others. It
// first waits for the change being saved, which may give the key more time;
// then nothing is dropped. It writes nothing itself: the state file loses
// the key at its next write, and New drops an expired one.
func (r *Relay) dropExpiredKey(t *target) {
	a := r.api
	if err := a.lockChanges(r.ctx); err != nil {
		return // Shutdown ran out of time
	}
	defer a.unlockChanges()
	a.mu.Lock()
	defer a.mu.Unlock()
	// One that is being revoked is not in a.keys: its targets are on hold,
	// and RevokeKey drops them or brings the key back.
	if k := a.keyOf(t); k != nil && a.keys[k.id] == k && k.expired(time.Now()) {
		delete(a.keys, k.id)
		a.forgetTargets(k.id)
	}
}

// close drops what t has queued, and returns the reports of it: one of how
// many events that was, with those taken from the queue whose attempt has
// not begun to send, after those of what changes had dropped before. A
// target that is removed gets nothing more; a paused one does after reopen.
func (t *target) close(removed bool, why string) []error {
	t.mu.Lock()
	t.removed = t.removed || removed
	t.paused, t.why = true, why
	n := len(t.waiting) + len(t.starting)
	t.dropped += uint64(n)
	for _, j := range t.starting {
		j.lost = true
	}
	t.waiting, t.starting = nil, nil
	reports := t.takeRefused()
	t.mu.Unlock()
	t.signal() // the worker ends once nothing is in flight
	if n > 0 {
		reports = append(reports, queueDroppedError(t, n, why))
	}

	return reports
}

// Why a target lost events of its queue; also whyKeyGone and whyScope.
const (
	whyRemoved = "the target was removed"
	whyPaused  = "the target was paused"
	whyFilter  = "the target's filter no longer lets them through"
)

func queueDroppedError(t *target, n int, why string) error {
	return fmt.Errorf("relay: events dropped from the queue of target %s: %d (%s)", banktext.Line(t.id), n, why)
}

// closeQueue closes t, for good if it is removed. What it had queued is one
// report, made with the other warnings of the change. a.changing is held.
func (a *api) closeQueue(t *target, removed bool, why string) {
	a.warnings = append(a.warnings, t.close(removed, why)...)
}

// forgive forgets since when t has failed.
func (t *target) forgive() {
	t.mu.Lock()
	t.failingSince = time.Time{}
	t.mu.Unlock()
}

func (t *target) reopen() {
	t.mu.Lock()
	t.paused = false
	t.mu.Unlock()
}

// forgetTargets removes the targets and the mailbox of owner, a key that is
// gone. a.changing is held, and a.mu for writing.
func (a *api) forgetTargets(owner string) {
	for _, l := range a.mail.forget(owner) {
		a.warnings = append(a.warnings, l.err())
	}
	a.targets = slices.DeleteFunc(a.targets, func(g registration) bool {
		if g.owner != owner {
			return false
		}
		a.closeQueue(g.target, true, whyKeyGone)

		return true
	})
}

// changeTargets makes one change of the targets. edit gets a copy of the
// list, under a.mu, and returns it changed; the change is in memory only
// once the state file has it, and an error leaves everything as it was.
func (a *api) changeTargets(ctx context.Context, edit func([]registration) ([]registration, error)) error {
	return a.changeTargetsThen(ctx, a.reportAll, edit)
}

// changeTargetsThen is changeTargets that gives the warnings of the change,
// once it has ended, to report.
func (a *api) changeTargetsThen(ctx context.Context, report func([]error),
	edit func([]registration) ([]registration, error),
) error {
	if err := a.startChange(ctx); err != nil {
		return err
	}
	defer func() { report(a.endChange()) }()

	return a.applyTargets(edit)
}

// applyTargets is changeTargets with a.changing held.
func (a *api) applyTargets(edit func([]registration) ([]registration, error)) error {
	a.mu.Lock()
	a.dropExpired(time.Now())
	next, err := edit(slices.Clone(a.targets))
	if err != nil {
		a.mu.Unlock()

		return err
	}
	known := make(map[*target]bool, len(a.targets))
	for _, g := range a.targets {
		known[g.target] = true
	}
	kept := make(map[*target]bool, len(next))
	refilled := make(map[string]bool) // owners whose slot gets a new target
	for _, g := range next {
		kept[g.target] = true
		if g.slot && !known[g.target] {
			refilled[g.owner] = true
		}
	}
	for _, g := range a.targets {
		// A target that another URL replaces is not held: the new one gets
		// no events before the save, and what the old one held would be
		// lost with it.
		if !kept[g.target] && !(g.slot && refilled[g.owner]) {
			g.target.hold()
			defer g.target.release()
		}
	}
	a.mu.Unlock()
	if err := a.save(nil, next); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.publish(next, kept)

	return nil
}

// publish puts next in memory in place of a.targets, and tells the queues.
// a.changing is held, and a.mu for writing.
func (a *api) publish(next []registration, kept map[*target]bool) {
	next = slices.DeleteFunc(next, func(g registration) bool {
		// The write that saved next saved the revocation of this key too.
		gone := validKeyID(g.owner) && a.keys[g.owner] == nil && a.revoked[g.owner] == nil
		kept[g.target] = !gone

		return gone
	})
	was := make(map[*target]bool, len(a.targets))
	for _, g := range a.targets {
		was[g.target] = g.off()
		if !kept[g.target] {
			a.closeQueue(g.target, true, whyRemoved)
		}
	}
	for i := range next {
		g := &next[i]
		if _, existing := was[g.target]; !existing && a.revoked[g.owner] != nil {
			// Registration was already being saved when revocation began.
			g.target.hold()
		}
		if g.recovered {
			g.recovered = false
			g.target.forgive()
		}
		switch {
		case g.off() && !was[g.target]:
			a.closeQueue(g.target, false, whyPaused)
		case !g.off() && was[g.target]:
			g.target.reopen()
		}
	}
	a.targets = next
}

// removeFailing removes t if it has not had a success for FailureTTL.
func (r *Relay) removeFailing(t *target) {
	a := r.api
	if err := a.lockChanges(r.ctx); err != nil {
		return // Shutdown ran out of time
	}
	removed := false
	err := a.applyTargets(func(gs []registration) ([]registration, error) {
		return slices.DeleteFunc(gs, func(g registration) bool {
			if g.target == t && t.failedFor(a.failureTTL, time.Now()) {
				removed = true
			}

			return g.target == t && removed
		}), nil
	})
	a.unlockChanges()
	switch {
	case err != nil:
		r.reportError(err)
	case removed:
		r.reportError(fmt.Errorf("relay: the target at %s was removed: every delivery failed for %s", banktext.Line(t.host), a.failureTTL))
	}
}

// saveHealth saves when t began to fail or stopped, so that a restart
// does not start the count of FailureTTL again.
func (r *Relay) saveHealth() {
	a := r.api
	if a.stateFile == "" {
		return
	}
	if err := a.lockChanges(r.ctx); err != nil {
		return // Shutdown ran out of time
	}
	err := a.save(nil, a.targets)
	a.unlockChanges()
	if err != nil {
		r.reportError(err)
	}
}

// storedTarget is a target in the state file and, with counters, in the
// answers of the API.
type storedTarget struct {
	ID            string `json:"id"`
	URL           string `json:"url"`
	Filter        Filter `json:"filter"`
	Owner         string `json:"owner"`
	Slot          bool   `json:"slot,omitempty"`
	Paused        bool   `json:"paused"`
	CreatedAt     int64  `json:"createdAt"`
	LastSuccessAt *int64 `json:"lastSuccessAt"`
	FailingSince  *int64 `json:"failingSince"`
}

// LogValue implements [slog.LogValuer]: the URL without its path.
func (s storedTarget) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", s.ID),
		slog.String("url", redact.URL(s.URL)),
		slog.Any("filter", s.Filter),
		slog.String("owner", s.Owner),
		slog.Bool("slot", s.Slot),
		slog.Bool("paused", s.Paused),
	)
}

// Format prints, for every verb, the masked view that
// [storedTarget.LogValue] gives slog.
func (s storedTarget) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

func (g *registration) stored() storedTarget {
	t := g.target
	t.mu.Lock()
	defer t.mu.Unlock()
	failingSince := t.failingSince
	if g.recovered {
		failingSince = time.Time{}
	}

	return storedTarget{
		ID: t.id, URL: t.url, Filter: g.filter, Owner: g.owner, Slot: g.slot, Paused: g.paused,
		CreatedAt: g.created.Unix(), LastSuccessAt: unixPtr(t.lastSuccess), FailingSince: unixPtr(failingSince),
	}
}

// restoreTargets puts the targets of the state file in memory; a.keys is
// loaded already. One that the options no longer allow is held back, not
// dropped, with a warning: a wrong option must not lose somebody's
// registration, nor keep the relay from starting.
func (a *api) restoreTargets(rows []storedTarget) error {
	ids := make(map[string]bool, len(rows))
	for i := range rows {
		s := &rows[i]
		invalid := func(why string) error { return fmt.Errorf("%w: target %d: %s", errState, i, why) }
		if !validTargetID(s.ID) || ids[s.ID] {
			return invalid("the id is not a target id, or appears twice")
		}
		ids[s.ID] = true
		switch s.Owner {
		case ownerAdmin, ownerAccount:
		case ownerAdopted:
			if s.Slot {
				return invalid("an adopted target has no slot")
			}
		default:
			if a.keys[s.Owner] == nil || !s.Slot {
				return invalid("the owner is not a key in the file")
			}
		}
		t, aerr := a.newDynamicTarget(s.Owner, s.URL)
		if aerr != nil {
			return invalid(aerr.text)
		}
		u, err := url.Parse(s.URL)
		if err != nil {
			return invalid("the URL cannot be parsed")
		}
		for j := range a.targets {
			if g := &a.targets[j]; g.owner == s.Owner && g.slot == s.Slot && sameURL(u, g.target.url) {
				return invalid("its owner has the URL twice")
			}
		}
		t.id = s.ID
		t.lastSuccess, t.failingSince = fromUnixPtr(s.LastSuccessAt), fromUnixPtr(s.FailingSince)
		a.targets = append(a.targets, registration{
			target: t, owner: s.Owner, slot: s.Slot, paused: s.Paused,
			created: time.Unix(s.CreatedAt, 0), filter: s.Filter,
		})
		last := len(a.targets) - 1
		if aerr := a.notAllowed(a.targets, last); aerr != nil {
			a.targets[last].heldBack = true
			a.warnings = append(a.warnings, fmt.Errorf(
				"relay: target %s of %s is paused, the options no longer allow it: %s", banktext.Line(s.ID), banktext.Line(s.Owner), aerr.text))
		}
		t.paused = a.targets[last].off()
	}

	return nil
}
