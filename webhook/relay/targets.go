package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

var (
	missingTarget   = &apiError{status: 404, code: "NOT_FOUND", text: "no such target"}
	fullKey         = &apiError{status: 409, code: "KEY_FULL", text: "no free target slot"}
	outOfScope      = &apiError{status: 403, code: "OUT_OF_SCOPE", text: "the key scope excludes this filter"}
	forbiddenTarget = &apiError{status: 422, code: "TARGET_ADDRESS_FORBIDDEN", text: "target address forbidden"}
	failedCheck     = &apiError{status: 422, code: "TARGET_CHECK_FAILED", text: "validation GET failed"}
)

func (a *api) dynamic(owner, raw string) (*target, *apiError) {
	privileged := owner == "admin" || owner == "account"
	if err := checkTargetURL(raw, a.ingress, privileged && a.allowPrivate); err != nil {
		if errors.Is(err, errBadURL) {
			return nil, badRequest("invalid target URL")
		}
		return nil, forbiddenTarget
	}
	t, err := newTarget(Target{URL: raw})
	if err != nil {
		return nil, badRequest("invalid target URL")
	}
	t.client = a.public
	if privileged {
		t.client = a.privileged
	}
	return t, nil
}

func validateTarget(ctx context.Context, t *target) *apiError {
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.url, http.NoBody)
	if err != nil {
		return failedCheck
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := t.client.Do(req)
	if errors.Is(err, errAddressForbidden) {
		return forbiddenTarget
	}
	if err != nil {
		return failedCheck
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return failedCheck
	}
	return nil
}

func (a *api) checkRule(owner string, f *Filter) *apiError {
	if validKeyID(owner) {
		k := a.keys[owner]
		if k == nil || k.expired(time.Now()) {
			return errForbidden
		}
		if f != nil && disjoint(&k.meta.scope, f) {
			return outOfScope
		}
	}
	return nil
}

// slotPlan is run again after network I/O. A concurrent registration,
// revocation or change to the key's limits must take effect immediately.
func (a *api) slotPlan(g registration, f *Filter) (index int, check bool, e *apiError) {
	if e = a.checkRule(g.owner, f); e != nil {
		return -1, false, e
	}
	limit := 0
	if g.slot {
		if k := a.keys[g.owner]; k != nil {
			limit = k.meta.maxTargets
		} else if g.owner == "account" {
			limit = 1
		}
	}
	u, _ := url.Parse(g.url)
	live := 0
	for i, old := range a.targets {
		if !a.live(old) {
			continue
		}
		live++
		if old.owner != g.owner || old.slot != g.slot {
			continue
		}
		if sameURL(u, old.url) {
			return i, limit == 1 || g.owner == "adopted", nil
		}
		if limit == 1 {
			return i, true, nil
		}
	}
	if limit > 1 && a.slotCount(g.owner) >= limit {
		return -1, false, fullKey
	}
	if live >= a.maxTargets {
		return -1, false, errNotAllowed
	}
	return -1, true, nil
}

func (a *api) addTarget(ctx context.Context, owner, raw string, slot bool, f *Filter) (registration, *registration, error) {
	t, e := a.dynamic(owner, raw)
	if e != nil {
		return registration{}, nil, e
	}
	g := register(t, owner, slot)
	if f != nil {
		g.rule = *f
	}
	a.mu.RLock()
	_, check, e := a.slotPlan(g, f)
	a.mu.RUnlock()
	if e != nil {
		return registration{}, nil, e
	}
	if check {
		if e = validateTarget(ctx, t); e != nil {
			return registration{}, nil, e
		}
	}
	var previous *registration
	err := a.changeTargets(func(gs *[]registration) *apiError {
		i, needsCheck, e := a.slotPlan(g, f)
		if e != nil {
			return e
		}
		if needsCheck && !check {
			return failedCheck
		}
		if i < 0 {
			*gs = append(*gs, g)

			return nil
		}
		old := (*gs)[i]
		u, _ := url.Parse(raw)
		if sameURL(u, old.url) {
			previous = &old
			g = old
			if owner == "adopted" {
				g.paused = false
				g.rule = Filter{}
			}
			if f != nil {
				g.rule = *f
			}
		}
		(*gs)[i] = g
		return nil
	})
	return g, previous, err
}

func (a *api) editTarget(c credential, id string, f *Filter, paused *bool, remove bool) (registration, error) {
	var result registration
	err := a.changeTargets(func(gs *[]registration) *apiError {
		for i, g := range *gs {
			if g.id != id || !a.live(g) || (!c.manages() && g.owner != c.key.ID) {
				continue
			}
			if remove {
				*gs = slices.Delete(*gs, i, i+1)
				return nil
			}
			if e := a.checkRule(g.owner, f); e != nil {
				return e
			}
			if f != nil {
				g.rule = *f
			}
			if paused != nil {
				g.paused = *paused
			}
			g.revision++
			(*gs)[i] = g
			result = g
			return nil
		}
		return missingTarget
	})
	return result, err
}

type targetAnswer struct {
	storedTarget
	Queued  int    `json:"queued"`
	Dropped uint64 `json:"dropped"`
}

func (g registration) answer() targetAnswer {
	s := g.stored()
	s.Slot = false
	g.mu.Lock()
	defer g.mu.Unlock()
	return targetAnswer{storedTarget: s, Queued: len(g.waiting), Dropped: g.dropped}
}

func (a *api) visible(c credential) ([]targetAnswer, string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := []targetAnswer{}
	owner := whoami(c).ID
	first := ""
	for _, g := range a.targets {
		if !a.live(g) || (!c.manages() && g.owner != owner) {
			continue
		}
		if g.owner == owner && g.slot && first == "" {
			first = g.url
		}
		out = append(out, g.answer())
	}
	return out, first
}

func (a *api) clientInfo(w http.ResponseWriter, c credential) {
	_, first := a.visible(c)
	if c.kind == credAccount {
		var info map[string]json.RawMessage
		if json.Unmarshal(c.profile, &info) != nil || info == nil {
			writeError(w, &apiError{status: 503, code: "BANK_UNAVAILABLE", text: "invalid bank profile", retryAfter: bankCheckInterval})
			return
		}
		info["webHookUrl"], _ = json.Marshal(first)
		writeJSON(w, 200, info)
		return
	}
	who := whoami(c)
	writeJSON(w, 200, map[string]any{"clientId": who.ID, "name": who.Name, "webHookUrl": first, "permissions": "", "accounts": []any{}, "jars": []any{}})
}

type targetFields struct {
	url    *string
	filter *Filter
	paused *bool
}

func readTargetFields(w http.ResponseWriter, req *http.Request) (targetFields, *apiError) {
	var f targetFields
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBodyBytes))
	if err != nil {
		return f, badRequest("cannot read target body")
	}
	ms, err := readBodyObject(data)
	if err != nil {
		return f, fieldsError(err)
	}
	for _, m := range ms {
		switch {
		case m.key == "filter":
			v, err := parseFilter(m.raw)
			if err != nil {
				return f, fieldsError(err)
			}
			f.filter = &v
		case m.key == "paused" && req.Method == http.MethodPatch:
			v, err := readJSON(m.raw)
			b, ok := v.(bool)
			if err != nil || !ok {
				return f, badRequest("paused must be a boolean")
			}
			f.paused = &b
		case req.Method == http.MethodPost && ((m.key == "webHookUrl" && req.URL.Path == "/personal/webhook") || (m.key == "url" && req.URL.Path == "/relay/v1/targets")):
			v, err := readJSON(m.raw)
			s, ok := v.(string)
			if err != nil || !ok {
				return f, badRequest("URL must be a string")
			}
			f.url = &s
		default:
			return f, badRequest("unexpected target field")
		}
	}
	if req.Method == http.MethodPost && f.url == nil {
		return f, badRequest("missing target URL")
	}
	return f, nil
}

func (r *Relay) handleTargets(w http.ResponseWriter, req *http.Request, c credential) {
	a := r.api
	if req.Method == http.MethodGet {
		if req.URL.Path == "/personal/client-info" {
			a.clientInfo(w, c)
			return
		}
		targets, _ := a.visible(c)
		writeJSON(w, 200, map[string]any{"targets": targets})
		return
	}
	var f targetFields
	if req.Method != http.MethodDelete {
		var e *apiError
		f, e = readTargetFields(w, req)
		if e != nil {
			writeError(w, e)
			return
		}
	}
	var g registration
	var err error
	slot := req.URL.Path == "/personal/webhook"
	owner := whoami(c).ID
	switch {
	case slot && *f.url == "":
		err = a.changeTargets(func(gs *[]registration) *apiError {
			*gs = slices.DeleteFunc(*gs, func(g registration) bool { return g.owner == owner && g.slot })
			return nil
		})
	case req.Method == http.MethodPost:
		g, _, err = a.addTarget(req.Context(), owner, *f.url, slot, f.filter)
	default:
		g, err = a.editTarget(c, strings.TrimPrefix(req.URL.Path, "/relay/v1/targets/"), f.filter, f.paused, req.Method == http.MethodDelete)
	}
	if err != nil {
		var e *apiError
		if !errors.As(err, &e) {
			e = r.keyError(err)
		}
		writeError(w, e)
	} else if slot || req.Method == http.MethodDelete {
		w.WriteHeader(200)
	} else {
		writeJSON(w, 200, g.answer())
	}
}
