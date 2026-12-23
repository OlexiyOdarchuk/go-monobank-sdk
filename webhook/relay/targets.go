package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Paths of the endpoints for targets. The first two are the bank's own,
// so a program sets its webhook at a relay as it does at the bank.
const (
	pathWebhook    = "/personal/webhook"
	pathClientInfo = "/personal/client-info"
	pathTargets    = "/relay/v1/targets"
)

// Errors about targets. None quotes a URL, nor anything a target answered.
var (
	errNoTarget = &apiError{status: http.StatusNotFound, code: "NOT_FOUND", text: "no such target"}
	errKeyFull  = &apiError{
		status: http.StatusConflict, code: "KEY_FULL", text: "the key has as many targets as it may",
	}
	errTooManyTargets = &apiError{
		status: http.StatusForbidden, code: "FORBIDDEN", text: "the relay holds as many targets as it may",
	}
	outOfScope = &apiError{
		status: http.StatusForbidden, code: "OUT_OF_SCOPE",
		text: "no event can pass both the filter and the key's scope",
	}
	errCheckFailed = &apiError{
		status: http.StatusUnprocessableEntity, code: "TARGET_CHECK_FAILED",
		text: "the target did not answer a GET with 200 within 5 seconds",
	}
)

func addressForbidden(why string) *apiError {
	return &apiError{status: http.StatusUnprocessableEntity, code: "TARGET_ADDRESS_FORBIDDEN", text: why}
}

// newDynamicTarget checks a URL sent over HTTP, or the bank's webhook to
// adopt, and returns a target for it. Only the account and the admin may
// use private addresses, and only with AllowPrivateTargets: their targets
// have a client of their own, so that a connection it opened is never
// used for the target of a key.
func (a *api) newDynamicTarget(owner, raw string) (*target, *apiError) {
	privileged := owner == ownerAdmin || owner == ownerAccount
	if err := checkTargetURL(raw, a.ingress, privileged && a.allowPrivate); err != nil {
		if errors.Is(err, errBadURL) {
			return nil, badRequest(err.Error())
		}

		return nil, addressForbidden(err.Error())
	}
	t, err := newTarget(Target{URL: raw})
	if err != nil {
		return nil, badRequest("the target's URL cannot be used")
	}
	t.id = newTargetID()
	t.client = a.strictClient
	if privileged {
		t.client = a.privilegedClient
	}

	return t, nil
}

// validate sends t the GET the bank sends a new webhook: it must answer
// 200 within 5 s. A redirect is another answer; it is not followed.
func (t *target) validate(ctx context.Context) *apiError {
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.url, http.NoBody)
	if err != nil {
		return errCheckFailed
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := t.client.Do(req)
	if errors.Is(err, errAddressForbidden) {
		return addressForbidden("the target's host has an address that is not globally reachable")
	}
	if err != nil {
		return errCheckFailed
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errCheckFailed
	}

	return nil
}

// slotLimit is how many slots owner has, 0 for no limit. a.mu is held.
func (a *api) slotLimit(owner string) int {
	if owner == ownerAccount {
		return 1
	}
	if k := a.keys[owner]; k != nil {
		return k.meta.maxTargets
	}

	return 0
}

// checkFilter checks that owner may use f, nil for none. a.mu is held.
func (a *api) checkFilter(owner string, f *Filter) *apiError {
	if !validKeyID(owner) {
		return nil
	}
	k := a.keys[owner]
	if k == nil || k.expired(time.Now()) {
		return errForbidden
	}
	if f == nil {
		return nil
	}
	switch err := checkScope(&k.meta.scope, f); {
	case err == nil:
		return nil
	case errors.Is(err, errOutOfScope):
		return outOfScope
	default:
		return fieldsError(err)
	}
}

// place tells where g goes in gs: over the registration at index i, or at
// the end when i is negative; and whether its URL has to be validated
// first. It follows the slot rules of relay/1. a.mu is held.
func (a *api) place(gs []registration, g *registration, f *Filter) (i int, validate bool, aerr *apiError) {
	if aerr := a.checkFilter(g.owner, f); aerr != nil {
		return 0, false, aerr
	}
	u, err := url.Parse(g.target.url)
	if err != nil {
		return 0, false, badRequest("the target's URL cannot be used")
	}
	limit := 0
	if g.slot {
		limit = a.slotLimit(g.owner)
	}
	used := 0
	for i := range gs {
		if gs[i].owner != g.owner || gs[i].slot != g.slot {
			continue
		}
		used++
		if sameURL(u, gs[i].target.url) {
			// One slot is set again as at the bank, with a GET; so is a
			// webhook adopted again. With more slots only the filter
			// changes.
			return i, limit == 1 || g.owner == ownerAdopted, nil
		}
		if limit == 1 {
			return i, true, nil
		}
	}
	if limit > 0 && used >= limit {
		return 0, false, errKeyFull
	}
	now, live := time.Now(), 0
	for i := range gs {
		if a.live(&gs[i], now) {
			live++
		}
	}
	if live >= a.maxTargets {
		return 0, false, errTooManyTargets
	}

	return -1, true, nil
}

// errValidateFirst is place's answer having changed since it was asked
// before the change: the URL has to be validated after all.
var errValidateFirst = errors.New("relay: the target has to be validated first")

// addTarget registers raw for owner, with f, nil when none was sent. It
// returns the registration, and what it replaced when that has the same
// URL.
func (a *api) addTarget(ctx context.Context, owner, raw string, slot bool, f *Filter) (added registration, before *registration, err error) {
	t, aerr := a.newDynamicTarget(owner, raw)
	if aerr != nil {
		return registration{}, nil, aerr
	}
	g := registration{target: t, owner: owner, slot: slot, created: time.Now()}
	if f != nil {
		g.filter = *f
	}
	a.mu.RLock()
	_, validate, aerr := a.place(a.targets, &g, f)
	a.mu.RUnlock()
	if aerr != nil {
		return registration{}, nil, aerr
	}
	for validated := false; ; {
		if validate && !validated {
			// No lock is held: it takes up to 5 s, and everything it
			// depends on is checked again below.
			if aerr := t.validate(ctx); aerr != nil {
				return registration{}, nil, aerr
			}
			validated = true
		}
		err := a.changeTargets(ctx, func(gs []registration) ([]registration, error) {
			i, needed, aerr := a.place(gs, &g, f)
			if aerr != nil {
				return nil, aerr
			}
			if needed && !validated {
				return nil, errValidateFirst
			}
			if i < 0 {
				added = g

				return append(gs, g), nil
			}
			added = g
			if u, err := url.Parse(raw); err == nil && sameURL(u, gs[i].target.url) {
				old := gs[i]
				before, added = &old, old.again(f, validated)
			}
			gs[i] = added

			return gs, nil
		})
		if !errors.Is(err, errValidateFirst) {
			return added, before, err
		}
		validate = true
	}
}

// again is g registered once more with the same URL, and with f, nil when
// none was sent: it keeps its queue and, without f, its filter. A webhook
// adopted again gets every event again, as from the bank. With validated
// it has just answered a GET, so failures count anew.
func (g registration) again(f *Filter, validated bool) registration {
	g.revision++
	g.recovered = validated
	if g.owner == ownerAdopted {
		g.paused, g.filter = false, Filter{}
	}
	if f != nil {
		g.filter = *f
	}

	return g
}

// ownTarget reports whether c may see and change g.
func (c credential) ownTarget(g *registration) bool { return c.manages() || g.owner == c.owner() }

// owner is c as the owner of targets.
func (c credential) owner() string { return whoami(c).ID }

// editTarget makes edit's changes to the target with the given id, or
// removes the target.
func (a *api) editTarget(ctx context.Context, c credential, id string, edit targetFields, remove bool) (registration, error) {
	var edited registration
	err := a.changeTargets(ctx, func(gs []registration) ([]registration, error) {
		i := slices.IndexFunc(gs, func(g registration) bool {
			return g.target.id == id && c.ownTarget(&g) && a.live(&g, time.Now())
		})
		if i < 0 {
			return nil, errNoTarget
		}
		if remove {
			return slices.Delete(gs, i, i+1), nil
		}
		g := &gs[i]
		if aerr := a.checkFilter(g.owner, edit.filter); aerr != nil {
			return nil, aerr
		}
		if edit.filter != nil {
			g.filter = *edit.filter
		}
		if edit.paused != nil {
			g.recovered = g.paused && !*edit.paused
			g.paused = *edit.paused
		}
		g.revision++
		edited = *g

		return gs, nil
	})

	return edited, err
}

// targetAnswer is a target in the answers of /relay/v1/targets.
type targetAnswer struct {
	storedTarget
	Queued  int    `json:"queued"`
	Dropped uint64 `json:"dropped"`
}

// LogValue implements [slog.LogValuer]: the target masked, and its
// counters.
func (t targetAnswer) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Any("target", t.storedTarget),
		slog.Int("queued", t.Queued),
		slog.Uint64("dropped", t.Dropped),
	)
}

// Format prints, for every verb, the masked view that
// [targetAnswer.LogValue] gives slog.
func (t targetAnswer) Format(s fmt.State, verb rune) { redact.Format(s, verb, t.LogValue()) }

func (g *registration) answer() targetAnswer {
	s := g.stored()
	s.Slot = false // not part of the protocol
	g.target.mu.Lock()
	defer g.target.mu.Unlock()

	return targetAnswer{storedTarget: s, Queued: len(g.target.waiting), Dropped: g.target.dropped}
}

func (r *Relay) listTargets(w http.ResponseWriter, c credential) {
	out := []targetAnswer{}
	for _, g := range r.registrations(true) {
		if c.ownTarget(&g) {
			out = append(out, g.answer())
		}
	}
	writeJSON(w, http.StatusOK, map[string][]targetAnswer{"targets": out})
}

// clientInfo answers GET /personal/client-info: what a monobank SDK reads
// to tell where its webhook points.
func (r *Relay) clientInfo(w http.ResponseWriter, c credential) {
	hook := ""
	for _, g := range r.registrations(true) {
		if g.slot && g.owner == c.owner() {
			hook = g.target.url

			break
		}
	}
	if c.kind != credAccount {
		who := whoami(c)
		writeJSON(w, http.StatusOK, struct {
			ClientID    string     `json:"clientId"`
			Name        string     `json:"name"`
			WebHookURL  string     `json:"webHookUrl"`
			Permissions string     `json:"permissions"`
			Accounts    []struct{} `json:"accounts"`
			Jars        []struct{} `json:"jars"`
		}{ClientID: who.ID, Name: who.Name, WebHookURL: hook, Accounts: []struct{}{}, Jars: []struct{}{}})

		return
	}
	// Every other member as the bank sent it.
	var info map[string]json.RawMessage
	quoted, err := json.Marshal(hook)
	if err != nil || json.Unmarshal(c.profile, &info) != nil || info == nil {
		writeError(w, &apiError{
			status: http.StatusServiceUnavailable, code: "BANK_UNAVAILABLE",
			text: "the bank's client-info could not be read; try again later", retryAfter: bankCheckInterval,
		})

		return
	}
	info["webHookUrl"] = quoted
	writeJSON(w, http.StatusOK, info)
}

// setWebhook answers POST /personal/webhook: it fills the credential's
// slot, or for an empty URL empties its slots.
func (r *Relay) setWebhook(w http.ResponseWriter, req *http.Request, c credential) {
	f, aerr := readTargetFields(w, req, "webHookUrl", "filter")
	if aerr == nil && f.url == nil {
		aerr = badRequest("the field \"webHookUrl\" is missing")
	}
	if aerr != nil {
		writeError(w, aerr)

		return
	}
	var err error
	if *f.url == "" {
		err = r.api.changeTargets(req.Context(), func(gs []registration) ([]registration, error) {
			return slices.DeleteFunc(gs, func(g registration) bool { return g.slot && g.owner == c.owner() }), nil
		})
	} else {
		_, _, err = r.api.addTarget(req.Context(), c.owner(), *f.url, true, f.filter)
	}
	if err != nil {
		writeError(w, r.targetError(err))

		return
	}
	w.WriteHeader(http.StatusOK)
}

// postTarget answers POST /relay/v1/targets: a target of the account or
// the admin that takes no slot.
func (r *Relay) postTarget(w http.ResponseWriter, req *http.Request, c credential) {
	f, aerr := readTargetFields(w, req, "url", "filter")
	if aerr == nil && (f.url == nil || *f.url == "") {
		aerr = badRequest("the field \"url\" is missing or empty")
	}
	if aerr != nil {
		writeError(w, aerr)

		return
	}
	g, _, err := r.api.addTarget(req.Context(), c.owner(), *f.url, false, f.filter)
	if err != nil {
		writeError(w, r.targetError(err))

		return
	}
	writeJSON(w, http.StatusOK, g.answer())
}

func (r *Relay) patchTarget(w http.ResponseWriter, req *http.Request, c credential, id string) {
	f, aerr := readTargetFields(w, req, "filter", "paused")
	if aerr != nil {
		writeError(w, aerr)

		return
	}
	g, err := r.api.editTarget(req.Context(), c, id, f, false)
	if err != nil {
		writeError(w, r.targetError(err))

		return
	}
	writeJSON(w, http.StatusOK, g.answer())
}

func (r *Relay) deleteTarget(w http.ResponseWriter, req *http.Request, c credential, id string) {
	if _, err := r.api.editTarget(req.Context(), c, id, targetFields{}, true); err != nil {
		writeError(w, r.targetError(err))

		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// targetError is the answer to an error of a change of targets.
func (r *Relay) targetError(err error) *apiError {
	var aerr *apiError
	if errors.As(err, &aerr) {
		return aerr
	}

	return r.keyError(err)
}

// targetFields are the members of a request about a target. A nil field
// was not sent.
type targetFields struct {
	url    *string
	filter *Filter
	paused *bool
}

// LogValue implements [slog.LogValuer]: the fields that were sent, the URL
// without its path.
func (f targetFields) LogValue() slog.Value {
	var attrs []slog.Attr
	if f.url != nil {
		attrs = append(attrs, slog.String("url", redact.URL(*f.url)))
	}
	if f.filter != nil {
		attrs = append(attrs, slog.Any("filter", *f.filter))
	}
	if f.paused != nil {
		attrs = append(attrs, slog.Bool("paused", *f.paused))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [targetFields.LogValue] gives slog.
func (f targetFields) Format(s fmt.State, verb rune) { redact.Format(s, verb, f.LogValue()) }

// readTargetFields reads the body of a request about a target, which may
// have the members named in allowed.
func readTargetFields(w http.ResponseWriter, req *http.Request, allowed ...string) (targetFields, *apiError) {
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBodyBytes))
	if err != nil {
		return targetFields{}, bodyError(err)
	}
	f, err := parseTargetFields(data, allowed)
	if err != nil {
		return targetFields{}, fieldsError(err)
	}

	return f, nil
}

func parseTargetFields(data []byte, allowed []string) (targetFields, error) {
	members, err := readBodyObject(data)
	if err != nil {
		return targetFields{}, err
	}
	var f targetFields
	for _, m := range members {
		if !slices.Contains(allowed, m.key) {
			return targetFields{}, unknownField(m.key)
		}
		if m.key == "filter" {
			filter, err := parseFilter(m.raw)
			if err != nil {
				return targetFields{}, err
			}
			f.filter = &filter

			continue
		}
		v, err := readJSON(m.raw)
		if m.key == "paused" {
			paused, ok := v.(bool)
			if err != nil || !ok {
				return targetFields{}, fmt.Errorf("%w: the field \"paused\" must be true or false", errBadBody)
			}
			f.paused = &paused

			continue
		}
		s, ok := v.(string)
		if err != nil || !ok {
			return targetFields{}, fmt.Errorf("%w: the field %q must be a string", errBadBody, m.key)
		}
		f.url = &s
	}

	return f, nil
}
