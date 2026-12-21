package relay

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// ProtocolHeader is on every answer of the relay's HTTP API, with the
// value "1": the protocol's major version.
const ProtocolHeader = "X-Mono-Relay"

const (
	// protocol is what GET /relay/v1/info names.
	protocol = "relay/1"
	// minAdminSecret is the shortest admin secret, in characters.
	minAdminSecret = 32
	// maxBodyBytes bounds a request body of the API. Bodies are a URL,
	// a name and a filter; the bound also keeps comparing a filter with
	// a scope, which takes time in the product of their lengths, cheap.
	maxBodyBytes = 64 << 10
)

// ErrInvalidAPIOptions indicates [APIOptions] that [New] refuses. The
// error names the field, never its value.
var ErrInvalidAPIOptions = errors.New("relay: invalid API options")

// APIOptions switches on the relay's HTTP API ([Options.API]): programs
// get relay keys and register their webhooks with the relay as
// they do with the bank. See "HTTP API" in the package documentation.
//
// [APIOptions.LogValue] and [APIOptions.Format] mask the ingress URL's
// path, the admin secret and the client id, and show only whether a
// state file is set.
type APIOptions struct {
	// IngressURL is where the bank posts events to this relay: the URL
	// of the webhook.Handler the relay is set on. Required. The relay
	// refuses it as a target.
	IngressURL string

	// AdminSecret is the operator's credential: everything over
	// /relay/v1 without the bank token. Optional; at least 32 characters
	// and not in the form of a relay key. The relay keeps only its
	// SHA-256.
	AdminSecret Secret

	// AccountCheck, when set, accepts the account's own monobank token,
	// checked with the bank. Off by default.
	AccountCheck *AccountCheck

	// StateFile is where keys and dynamic targets are kept between restarts, as JSON written
	// with mode 0600; empty keeps them in memory only. [New] reads it,
	// makes it 0600 if others may read or write it, and removes the
	// temporary files an interrupted write left next to it. Each write
	// replaces the file with a new one by rename, so a symlink at this
	// path is replaced by a regular file. One process per state file: two
	// relays sharing it overwrite each other, and the last write wins.
	StateFile string

	// TrustedProxies are the reverse proxies in front of the API. Only
	// when a request comes from one of them is X-Forwarded-For read, for
	// the client address the limit on failed credentials counts by; the
	// proxy must set or append that header. Without this option every
	// client behind a proxy has the proxy's address and shares its
	// counter. A hop in X-Forwarded-For may carry a port; a hop that is
	// not an address (such as "unknown") is counted per proxy that sent
	// it, apart from every other client.
	TrustedProxies []netip.Prefix

	// AllowPrivateTargets lets the account and the admin register
	// targets at addresses that are not globally reachable. Relay keys
	// never may.
	AllowPrivateTargets bool

	// MaxKeys bounds the keys the relay holds; 0 means 256.
	MaxKeys int
	// MaxTargets bounds registered and static targets together. Zero means 256.
	MaxTargets int
	// FailureTTL removes a non-static target on a failed attempt after
	// this long without success. Zero means 24 hours.
	FailureTTL time.Duration
}

// LogValue implements [slog.LogValuer].
func (o APIOptions) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("ingressURL", redact.URL(o.IngressURL)),
		slog.Any("adminSecret", o.AdminSecret),
		slog.Bool("stateFile", o.StateFile != ""),
		slog.Int("trustedProxies", len(o.TrustedProxies)),
		slog.Bool("allowPrivateTargets", o.AllowPrivateTargets),
		slog.Int("maxKeys", o.MaxKeys),
	}
	if o.AccountCheck != nil {
		attrs = append(attrs, slog.Any("accountCheck", *o.AccountCheck))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [APIOptions.LogValue] gives slog.
func (o APIOptions) Format(s fmt.State, verb rune) { redact.Format(s, verb, o.LogValue()) }

// api is the state of the HTTP API.
type api struct {
	adopting           chan struct{}
	ingress            string
	admin              *[sha256.Size]byte // nil: no admin secret
	check              *accountCheck      // nil: the account token is refused
	stateFile          string
	trustedProxies     []netip.Prefix
	allowPrivate       bool
	maxKeys            int
	maxTargets         int
	failureTTL         time.Duration
	public, privileged *http.Client
	targets            []registration
	report             func(error)

	failures failureLimiter

	// mu guards targets, keys (other than their lastUsed) and gen.
	mu   sync.RWMutex
	keys map[string]*apiKey
	// gen counts changes of keys.
	gen uint64

	// saveMu serializes writes of the state file; it is taken before mu,
	// never while mu is held.
	saveMu sync.Mutex
	// savedGen is the generation in the state file; guarded by saveMu.
	savedGen uint64
	// write replaces the state file; a field so tests can slow it down.
	write func(path string, data []byte) error
}

func newAPI(o *APIOptions, owner *owner, report func(error)) (*api, error) {
	if o.IngressURL == "" {
		return nil, fmt.Errorf("%w: IngressURL is empty", ErrInvalidAPIOptions)
	}
	insecure := errors.New("insecure")
	if err := webhookurl.Check(o.IngressURL, errors.New("IngressURL"), insecure); err != nil && !errors.Is(err, insecure) {
		return nil, fmt.Errorf("%w: %w", ErrInvalidAPIOptions, err)
	}
	a := &api{
		adopting:     make(chan struct{}, 1),
		ingress:      o.IngressURL,
		stateFile:    o.StateFile,
		allowPrivate: o.AllowPrivateTargets,
		maxKeys:      o.MaxKeys,
		report:       report,
	}
	if o.MaxTargets < 0 || o.FailureTTL < 0 {
		return nil, fmt.Errorf("%w: negative target limit or failure interval", ErrInvalidAPIOptions)
	}
	a.maxTargets, a.failureTTL = o.MaxTargets, o.FailureTTL
	if a.maxTargets == 0 {
		a.maxTargets = 256
	}
	if a.failureTTL == 0 {
		a.failureTTL = 24 * time.Hour
	}
	a.public = newTargetClient(newTargetDialer(false))
	a.privileged = newTargetClient(newTargetDialer(o.AllowPrivateTargets))
	a.write = func(path string, data []byte) error { return writeFileAtomic(path, data, report) }
	if a.maxKeys < 0 {
		return nil, fmt.Errorf("%w: MaxKeys is negative", ErrInvalidAPIOptions)
	}
	if a.maxKeys == 0 {
		a.maxKeys = defaultMaxKeys
	}
	if s := o.AdminSecret.Reveal(); s != "" {
		if utf8.RuneCountInString(s) < minAdminSecret {
			return nil, fmt.Errorf("%w: AdminSecret is shorter than %d characters", ErrInvalidAPIOptions, minAdminSecret)
		}
		if _, ok := parseKey(s); ok {
			return nil, fmt.Errorf("%w: AdminSecret has the form of a relay key", ErrInvalidAPIOptions)
		}
		d := sha256.Sum256([]byte(s))
		a.admin = &d
	}
	if o.AccountCheck != nil {
		c, err := newAccountCheck(o.AccountCheck, owner)
		if err != nil {
			return nil, err
		}
		a.check = c
	}
	for i, p := range o.TrustedProxies {
		if !p.IsValid() {
			return nil, fmt.Errorf("%w: TrustedProxies[%d] is not a valid prefix", ErrInvalidAPIOptions, i)
		}
		a.trustedProxies = append(a.trustedProxies, p.Masked())
	}
	keys := make(map[string]*apiKey)
	if a.stateFile != "" {
		var err error
		if keys, err = a.loadState(a.stateFile); err != nil {
			return nil, err
		}
	}
	a.keys = keys

	return a, nil
}

// APIHandler returns the relay's HTTP API (protocol relay/1). Serve it at
// the root of a host of its own, the API base URL programs use instead of
// https://api.monobank.ua: monobank SDKs drop a base URL's path. It may
// be the ingress's host, with the webhook.Handler on its own path.
//
// It answers GET /relay/v1/info, /relay/v1/whoami and /relay/v1/keys,
// and 404 for any /bank/* path, which a relay never serves: programs
// fetch the bank's key from the bank. Without [Options.API] every path is
// 404. Once [Relay.Shutdown] is called, every answer is 503
// SHUTTING_DOWN.
//
// The client address, which the limit on failed credentials counts by,
// is the request's RemoteAddr, or from X-Forwarded-For when RemoteAddr is
// one of [APIOptions.TrustedProxies].
func (r *Relay) APIHandler() http.Handler { return http.HandlerFunc(r.serveAPI) }

func (r *Relay) serveAPI(w http.ResponseWriter, req *http.Request) {
	h := w.Header()
	h.Set(ProtocolHeader, "1")
	h.Set("Cache-Control", "no-store")
	path := req.URL.Path
	if path == "/bank" || strings.HasPrefix(path, "/bank/") || r.api == nil {
		writeError(w, errNoEndpoint)

		return
	}
	if r.Stopping() {
		writeError(w, &apiError{status: http.StatusServiceUnavailable, code: "SHUTTING_DOWN", text: "the relay is stopping"})

		return
	}
	a := r.api
	switch {
	case path == "/personal/webhook" && req.Method == http.MethodPost,
		path == "/personal/client-info" && req.Method == http.MethodGet,
		path == "/relay/v1/targets" && (req.Method == http.MethodGet || req.Method == http.MethodPost),
		strings.HasPrefix(path, "/relay/v1/targets/") && (req.Method == http.MethodPatch || req.Method == http.MethodDelete):
		if c, ok := a.authorize(w, req, path == "/relay/v1/targets" && req.Method == http.MethodPost); ok {
			r.handleTargets(w, req, c)
		}
	case path == "/relay/v1/info" && req.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]string{"protocol": protocol})
	case path == "/relay/v1/whoami" && req.Method == http.MethodGet:
		if cred, ok := a.authorize(w, req, false); ok {
			writeJSON(w, http.StatusOK, whoami(cred))
		}
	case path == "/relay/v1/keys" && (req.Method == http.MethodGet || req.Method == http.MethodPost):
		if _, ok := a.authorize(w, req, true); !ok {
			return
		}
		if req.Method == http.MethodGet {
			r.listKeys(w)
		} else {
			r.issueKey(w, req)
		}
	case strings.HasPrefix(path, "/relay/v1/keys/") && (req.Method == http.MethodPatch || req.Method == http.MethodDelete):
		if _, ok := a.authorize(w, req, true); !ok {
			return
		}
		id := strings.TrimPrefix(path, "/relay/v1/keys/")
		if req.Method == http.MethodPatch {
			r.updateKey(w, req, id)
		} else {
			r.revokeKey(w, req, id)
		}
	default:
		writeError(w, errNoEndpoint)
	}
}

var errNoEndpoint = &apiError{status: http.StatusNotFound, code: "NOT_FOUND", text: "no such endpoint"}

// authorize authenticates req and, with manage, requires the account or
// the admin. It writes the error answer itself.
func (a *api) authorize(w http.ResponseWriter, req *http.Request, manage bool) (credential, bool) {
	cred, aerr := a.authenticate(req)
	if aerr == nil && manage && !cred.manages() {
		aerr = errNotAllowed
	}
	if aerr != nil {
		writeError(w, aerr)

		return credential{}, false
	}

	return cred, true
}

// whoamiAnswer is the answer of GET /relay/v1/whoami.
type whoamiAnswer struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Scope Filter `json:"scope"`
	// MaxTargets is null for the admin, who has no limit.
	MaxTargets *int   `json:"maxTargets"`
	ExpiresAt  *int64 `json:"expiresAt"`
}

func whoami(c credential) whoamiAnswer {
	switch c.kind {
	case credKey:
		n := c.key.MaxTargets

		return whoamiAnswer{
			Kind: "key", ID: c.key.ID, Name: c.key.Name, Scope: c.key.Scope,
			MaxTargets: &n, ExpiresAt: unixPtr(c.key.ExpiresAt),
		}
	case credAccount:
		// The account token has one slot, shared by every program using it.
		one := 1

		return whoamiAnswer{Kind: "account", ID: "account", Name: "account", MaxTargets: &one}
	default:
		return whoamiAnswer{Kind: "admin", ID: "admin", Name: "admin"}
	}
}

// keyAnswer is a key in the answers of GET and PATCH /relay/v1/keys.
type keyAnswer struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Scope      Filter `json:"scope"`
	MaxTargets int    `json:"maxTargets"`
	ExpiresAt  *int64 `json:"expiresAt"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt *int64 `json:"lastUsedAt"`
}

func newKeyAnswer(k KeyInfo) keyAnswer {
	return keyAnswer{
		ID: k.ID, Name: k.Name, Scope: k.Scope, MaxTargets: k.MaxTargets,
		ExpiresAt: unixPtr(k.ExpiresAt), CreatedAt: k.CreatedAt.Unix(), LastUsedAt: unixPtr(k.LastUsedAt),
	}
}

func (r *Relay) listKeys(w http.ResponseWriter) {
	keys, err := r.Keys()
	if err != nil {
		writeError(w, r.keyError(err))

		return
	}
	out := make([]keyAnswer, len(keys))
	for i, k := range keys {
		out[i] = newKeyAnswer(k)
	}
	writeJSON(w, http.StatusOK, map[string][]keyAnswer{"keys": out})
}

func (r *Relay) issueKey(w http.ResponseWriter, req *http.Request) {
	f, aerr := readKeyBody(w, req)
	if aerr != nil {
		writeError(w, aerr)

		return
	}
	var kr KeyRequest
	if f.name != nil {
		kr.Name = *f.name
	}
	if f.scope != nil {
		kr.Scope = *f.scope
	}
	if f.maxTargets != nil {
		kr.MaxTargets = *f.maxTargets
	}
	if f.expiresAt != nil {
		kr.ExpiresAt = *f.expiresAt
	}
	issued, err := r.IssueKey(req.Context(), kr)
	if err != nil {
		writeError(w, r.keyError(err))

		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}{ID: issued.Info.ID, Key: issued.Key.Reveal()})
}

func (r *Relay) updateKey(w http.ResponseWriter, req *http.Request, id string) {
	f, aerr := readKeyBody(w, req)
	if aerr != nil {
		writeError(w, aerr)

		return
	}
	info, err := r.UpdateKey(req.Context(), id, KeyUpdate{
		Name: f.name, Scope: f.scope, MaxTargets: f.maxTargets, ExpiresAt: f.expiresAt,
	})
	if err != nil {
		writeError(w, r.keyError(err))

		return
	}
	writeJSON(w, http.StatusOK, newKeyAnswer(info))
}

func (r *Relay) revokeKey(w http.ResponseWriter, req *http.Request, id string) {
	if err := r.RevokeKey(req.Context(), id); err != nil {
		writeError(w, r.keyError(err))

		return
	}
	w.WriteHeader(http.StatusOK)
}

// readKeyBody reads the body of a key request, at most maxBodyBytes.
func readKeyBody(w http.ResponseWriter, req *http.Request) (keyFields, *apiError) {
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return keyFields{}, badRequest(fmt.Sprintf("the body is larger than %d bytes", maxBodyBytes))
		}

		return keyFields{}, badRequest("the body could not be read")
	}
	f, err := readKeyFields(data)
	if err != nil {
		return keyFields{}, fieldsError(err)
	}

	return f, nil
}

func badRequest(text string) *apiError {
	return &apiError{status: http.StatusBadRequest, code: "BAD_REQUEST", text: text}
}

// fieldsError is the answer to a body or filter the relay refuses. The
// error texts name fields, never values.
func fieldsError(err error) *apiError {
	if errors.Is(err, errBadFilter) {
		return &apiError{status: http.StatusBadRequest, code: "BAD_FILTER", text: err.Error()}
	}

	return badRequest(err.Error())
}

// keyError is the answer to an error of a key method.
func (r *Relay) keyError(err error) *apiError {
	switch {
	case errors.Is(err, errBadFilter), errors.Is(err, ErrInvalidKeyRequest), errors.Is(err, errBadBody):
		return fieldsError(err)
	case errors.Is(err, ErrKeyNotFound):
		return &apiError{status: http.StatusNotFound, code: "NOT_FOUND", text: "no such key"}
	case errors.Is(err, ErrTooManyKeys):
		return &apiError{status: http.StatusForbidden, code: "FORBIDDEN", text: "the relay holds as many keys as it may"}
	default:
		r.reportError(err)

		return &apiError{status: http.StatusInternalServerError, code: "INTERNAL_ERROR", text: "the change could not be saved"}
	}
}

// writeError writes e in the bank's shape, {"errCode", "errText"}.
func writeError(w http.ResponseWriter, e *apiError) {
	if e.retryAfter > 0 {
		secs := int64(math.Ceil(e.retryAfter.Seconds()))
		w.Header().Set("Retry-After", strconv.FormatInt(max(secs, 1), 10))
	}
	writeJSON(w, e.status, struct {
		ErrCode string `json:"errCode"`
		ErrText string `json:"errText"`
	}{ErrCode: e.code, ErrText: e.text})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		body = []byte(`{"errCode":"INTERNAL_ERROR","errText":"the answer could not be written"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
