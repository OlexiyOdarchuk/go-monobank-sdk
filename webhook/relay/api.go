package relay

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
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
// get relay keys and register their webhooks with the relay as they do
// with the bank. See "HTTP API" in the package documentation.
//
// [APIOptions.LogValue] and [APIOptions.Format] mask the ingress URL's
// path, the admin secret and the client id, and show only whether a
// state file is set.
type APIOptions struct {
	// IngressURL is where the bank posts events to this relay: the URL
	// of the webhook.Handler the relay is set on. Required. The relay
	// refuses it as a target.
	//
	// Its host and port are written as for a target registered over HTTP: a
	// DNS name in ASCII (its xn-- form), without "_", or an IP address in
	// canonical form, and no empty port or one with a leading zero. Plain
	// http, a private address and any port are allowed. [New] also refuses an
	// address with a backslash, text that is not UTF-8 or a path segment "."
	// or "..".
	IngressURL string

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// reading starts; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// AdminSecret is the operator's credential: everything over
	// /relay/v1 without the bank token. Optional; at least 32 characters,
	// not in the form of a relay key, with no space or tab at either end
	// and no other control character anywhere: X-Token cannot carry them,
	// so the secret would never match. Nor with a character outside ASCII,
	// which the SDK's own clients refuse in a token. The relay keeps only its SHA-256.
	//
	// Removing it pauses the admin's targets at the next start. Changing
	// its value does not: delete by hand the targets that were added with
	// a leaked secret.
	AdminSecret Secret

	// AccountCheck, when set, accepts the account's own monobank token,
	// checked with the bank. Off by default.
	AccountCheck *AccountCheck

	// StateFile is where keys and the targets registered over HTTP are
	// kept between restarts, as JSON written with mode 0600; empty keeps
	// them in memory only. Keep it as a secret: it holds the targets' full
	// URLs. [New] reads it, makes it 0600 if others may read or write it, and removes the
	// temporary files an interrupted write left next to it. Each write
	// replaces the file with a new one by rename, so a symlink at this
	// path is replaced by a regular file. A relative path is made absolute
	// once, in [New], which fails if the working directory is unknown. New
	// also fails, with an error that matches [fs.ErrNotExist], if the
	// directory of the file does not exist; it does not create one.
	//
	// One relay at a time has the file: [New] locks the file with the same
	// name and ".lock" beside it, waits up to 30 s for another process or
	// relay to end, and then fails with [ErrStateFileInUse]. Stop the old
	// process before, or while, the new one starts, and give both the same
	// path, not a link to the file: see "One process at a
	// time" in the package documentation. Keep the file on a local disk.
	//
	// A target in it that the options no longer allow (IngressURL,
	// AllowPrivateTargets or MaxTargets changed, or its owner's credential
	// is not set) is loaded paused and reported to OnError with its id and
	// owner; the file keeps it as it was. A file that is damaged stops
	// [New]: see "State file" in the package documentation.
	StateFile string

	// TrustedProxies are the reverse proxies in front of the API. Only
	// when a request comes from one of them is X-Forwarded-For read, for
	// the client address the limit on failed credentials counts by; the
	// proxy must set or append that header. Without this option every
	// client behind a proxy has the proxy's address and shares its
	// counter. A hop in X-Forwarded-For may carry a port; a hop that is
	// not an address (such as "unknown") is counted per proxy that sent
	// it, apart from every other client.
	//
	// An IPv4-mapped prefix means the IPv4 prefix it holds:
	// ::ffff:10.0.0.0/104 is 10.0.0.0/8, and ::ffff:0:0/96 is 0.0.0.0/0,
	// every IPv4 address. [New] refuses a mapped prefix shorter than /96,
	// and any other IPv6 prefix that covers the mapped range, such as ::/0:
	// it would match no IPv4 proxy.
	// List only your own proxies: the X-Forwarded-For of every address in
	// these prefixes is believed.
	TrustedProxies []netip.Prefix

	// AllowPrivateTargets lets the account and the admin register
	// targets at addresses that are not globally reachable. Relay keys
	// never may.
	AllowPrivateTargets bool

	// MaxKeys bounds the keys the relay holds; 0 means 256.
	MaxKeys int

	// MaxTargets bounds the targets the relay holds, those of
	// Options.Targets included; 0 means 256. Of more in the state file,
	// the last are paused.
	MaxTargets int

	// FailureTTL is how long a target registered over HTTP, or adopted,
	// may fail: the time counts from its first failed attempt after a
	// success, so one that gets no events is not failing. The first failed
	// attempt after that time removes the target, once at least three events
	// have been given up for it since it began to fail: the third attempt
	// failed, or the answer was not one to retry. The attempts of one event
	// count once. The events are counted in memory, so after a restart from
	// zero; the time is in the state file. A paused target is not
	// removed, and a failure of an attempt that a pause overtook does not count. 0 means 24 hours. Targets from
	// Options.Targets are never removed.
	FailureTTL time.Duration

	// MaxPullBytes bounds the bodies of the events that wait to be pulled
	// (GET /relay/v1/events/next), over all keys; a body waiting for
	// several keys counts once. 0 means 64 MiB. Past it the key whose
	// events are largest in total loses its oldest ones. webhook.NewHandler
	// refuses a relay with less than its own webhook.Options.MaxBodyBytes,
	// because an event that size could never be pulled. The number of
	// events is bounded too: 1024 per key.
	MaxPullBytes int64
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
		slog.Int("maxTargets", o.MaxTargets),
		slog.Duration("failureTTL", o.FailureTTL),
		slog.Int64("maxPullBytes", o.MaxPullBytes),
		slog.Duration("bodyTimeout", o.BodyTimeout),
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
	bodyTimeout    time.Duration
	ingress        string
	admin          *[sha256.Size]byte // nil: no admin secret
	check          *accountCheck      // nil: the account token is refused
	stateFile      string
	trustedProxies []netip.Prefix
	allowPrivate   bool
	maxKeys        int
	maxTargets     int
	failureTTL     time.Duration
	report         func(error)
	stopping       func() bool                    // Relay.Stopping
	moveUnsent     func(from, to *target) []error // Relay.moveUnsent

	// strictClient is for the targets of keys and adopted ones,
	// privilegedClient for those of the account and the admin, which may
	// have private addresses with allowPrivate. They share no connections.
	strictClient     *http.Client
	privilegedClient *http.Client

	checks checkLimiter

	// adopting lets one AdoptExisting run at a time.
	adopting chan struct{}

	failures failureLimiter

	// mail holds the events of the keys that pull. Its lock is taken after
	// mu.
	mail *mailboxes

	// mu guards keys (other than their lastUsed), revoked and targets. It
	// is held for memory only, never during a write of the state file; a
	// target's own lock is taken after it.
	mu   sync.RWMutex
	keys map[string]*apiKey
	// revoked are keys no longer in keys whose removal is not in the
	// state file yet.
	revoked map[string]*apiKey
	// targets are all targets, those from code first. Changed only while
	// changing is held too.
	targets []registration

	// changing is held for the whole of a change of keys or targets, the write
	// of the state file included, so changes are made one at a time (see
	// lockChanges). It is taken before mu, never while mu is held.
	changing chan struct{}
	// warnings are errors that did not undo a change, to report once
	// changing is free; guarded by changing.
	warnings []error
	// write replaces the state file; a field so tests can slow it down.
	write func(path string, data []byte) error
	// lock is the open lock file of the state file, nil without one. It is
	// held here until the last write is over (see endChanges): a file that
	// nothing refers to is closed, and its lock lost. Guarded by changing.
	lock *os.File
}

// mappedRange is the first address of ::ffff:0:0/96. A prefix not written
// in the mapped form holds it only when it holds the whole range.
var mappedRange = netip.MustParseAddr("::ffff:0:0")

// checkIngressURL checks an [APIOptions.IngressURL]. Its host and port are
// written as for a target registered over HTTP; plain http, a private address
// and any port are the operator's choice.
func checkIngressURL(raw string) error {
	invalid, insecure := errors.New("IngressURL"), errors.New("insecure")
	if err := webhookurl.Check(raw, invalid, insecure); err != nil && !errors.Is(err, insecure) {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil {
		// Check has parsed it. The error of url.Parse quotes raw.
		return fmt.Errorf("%w: it cannot be parsed", invalid)
	}

	if err := portAsWritten(u, invalid, "from 1 to 65535, without a leading zero", func(int) bool { return true }); err != nil {
		return err
	}
	_, err = hostAsWritten(u, invalid)

	return err
}

// newAPI checks o, and then locks and reads the state file. static are the targets from
// code, which the API lists and may change until the process ends.
func newAPI(o *APIOptions, owner *owner, static []*target, report func(error)) (*api, error) {
	if o.IngressURL == "" {
		return nil, fmt.Errorf("%w: IngressURL is empty", ErrInvalidAPIOptions)
	}
	if err := checkIngressURL(o.IngressURL); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidAPIOptions, err)
	}
	a := &api{
		ingress:      o.IngressURL,
		bodyTimeout:  o.BodyTimeout,
		stateFile:    o.StateFile,
		allowPrivate: o.AllowPrivateTargets,
		maxKeys:      o.MaxKeys,
		maxTargets:   o.MaxTargets,
		failureTTL:   o.FailureTTL,
		report:       report,

		strictClient:     newTargetClient(newTargetDialer(false)),
		privilegedClient: newTargetClient(newTargetDialer(o.AllowPrivateTargets)),
		adopting:         make(chan struct{}, 1),
		revoked:          make(map[string]*apiKey),
		changing:         make(chan struct{}, 1),
		write:            writeFileAtomic,
	}
	if a.maxKeys < 0 {
		return nil, fmt.Errorf("%w: MaxKeys is negative", ErrInvalidAPIOptions)
	}
	if a.maxKeys == 0 {
		a.maxKeys = defaultMaxKeys
	}
	if a.maxTargets < 0 {
		return nil, fmt.Errorf("%w: MaxTargets is negative", ErrInvalidAPIOptions)
	}
	if a.maxTargets == 0 {
		a.maxTargets = defaultMaxTargets
	}
	if a.failureTTL < 0 {
		return nil, fmt.Errorf("%w: FailureTTL is negative", ErrInvalidAPIOptions)
	}
	if a.failureTTL == 0 {
		a.failureTTL = defaultFailureTTL
	}
	if o.MaxPullBytes < 0 {
		return nil, fmt.Errorf("%w: MaxPullBytes is negative", ErrInvalidAPIOptions)
	}
	a.mail = newMailboxes(cmp.Or(o.MaxPullBytes, defaultMaxPullBytes))
	if s := o.AdminSecret.Reveal(); s != "" {
		if utf8.RuneCountInString(s) < minAdminSecret {
			return nil, fmt.Errorf("%w: AdminSecret is shorter than %d characters", ErrInvalidAPIOptions, minAdminSecret)
		}
		if _, ok := parseKey(s); ok {
			return nil, fmt.Errorf("%w: AdminSecret has the form of a relay key", ErrInvalidAPIOptions)
		}
		// RFC 9110, 5.5: whitespace around a header's value is not part of
		// it.
		if strings.Trim(s, " \t") != s {
			return nil, fmt.Errorf("%w: AdminSecret begins or ends with a space or a tab, which no X-Token can carry",
				ErrInvalidAPIOptions)
		}
		// net/http answers 400 to a request with one of these in a header.
		if strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }) {
			return nil, fmt.Errorf("%w: AdminSecret has a control character, which no X-Token can carry", ErrInvalidAPIOptions)
		}
		// The rest of what a client of the SDK refuses as its token.
		if auth.NewPersonal(s).SetAuth(&http.Request{Header: http.Header{}}) != nil {
			return nil, fmt.Errorf("%w: AdminSecret has a character outside ASCII, or a space at an end, "+
				"which the SDK's clients refuse in a token", ErrInvalidAPIOptions)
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
		if p.Addr().Is4In6() {
			if p.Bits() < 96 {
				return nil, fmt.Errorf("%w: TrustedProxies[%d] is a mapped prefix shorter than /96", ErrInvalidAPIOptions, i)
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		} else if p.Contains(mappedRange) {
			return nil, fmt.Errorf("%w: TrustedProxies[%d] covers the IPv4-mapped range but matches no IPv4 proxy; "+
				"write IPv4 proxies as IPv4 prefixes, and one IPv6 address with /128, as ::1/128", ErrInvalidAPIOptions, i)
		}
		a.trustedProxies = append(a.trustedProxies, p.Masked())
	}
	if len(static) > a.maxTargets {
		return nil, fmt.Errorf("%w: MaxTargets is less than the targets in Options.Targets", ErrInvalidAPIOptions)
	}
	for _, t := range static {
		a.targets = append(a.targets, registration{target: t, owner: ownerStatic, created: time.Now(), filter: t.filter})
	}
	a.keys = make(map[string]*apiKey)
	if a.stateFile != "" {
		// Last: the options are checked before the wait for the lock.
		if err := a.openState(); err != nil {
			return nil, err
		}
	}

	return a, nil
}

// APIHandler returns the relay's HTTP API (protocol relay/1). Serve it at
// the root of a host of its own, the API base URL programs use instead of
// https://api.monobank.ua: monobank SDKs drop a base URL's path. It may
// be the ingress's host, with the webhook.Handler on its own path.
//
// It answers POST /personal/webhook and GET /personal/client-info, as the
// bank does, and /relay/v1/info, /relay/v1/whoami, /relay/v1/keys,
// /relay/v1/targets and /relay/v1/events/next, and 404 for any /bank/*
// path, which a relay never serves: programs
// fetch the bank's key from the bank. Another method on one of its paths,
// HEAD and OPTIONS too, is 405 METHOD_NOT_ALLOWED with Allow. Without [Options.API] every path is
// 404. Once [Relay.Shutdown] is called, every answer except /bank/* is
// 503 SHUTTING_DOWN.
//
// A pull waits up to 25 s. For that time the handler moves the deadlines
// that the server's ReadTimeout and WriteTimeout set, not shorter than
// these timeouts; a deadline set by middleware is replaced. Behind middleware
// whose ResponseWriter has no Unwrap method it cannot, and both have to be
// 26 s or more, or unset. The same goes for a proxy in front of the API.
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
		writeError(w, errShuttingDown)

		return
	}
	id, isKey := strings.CutPrefix(path, "/relay/v1/keys/")
	isKey = isKey && id != "" && !strings.Contains(id, "/")
	targetID, isTarget := strings.CutPrefix(path, pathTargets+"/")
	isTarget = isTarget && targetID != "" && !strings.Contains(targetID, "/")
	var allow []string
	switch {
	case path == pathWebhook:
		allow = []string{http.MethodPost}
	case path == "/relay/v1/info", path == "/relay/v1/whoami", path == pathClientInfo, path == pathEvents:
		allow = []string{http.MethodGet}
	case path == "/relay/v1/keys", path == pathTargets:
		allow = []string{http.MethodGet, http.MethodPost}
	case isKey, isTarget:
		allow = []string{http.MethodPatch, http.MethodDelete}
	default:
		writeError(w, errNoEndpoint)

		return
	}
	if !slices.Contains(allow, req.Method) {
		h.Set("Allow", strings.Join(allow, ", "))
		writeError(w, errMethod)

		return
	}
	if path == "/relay/v1/info" {
		writeJSON(w, http.StatusOK, map[string]any{"protocol": protocol, "features": []string{"pull"}})

		return
	}
	// Any credential may read about itself and manage its own targets;
	// keys, and targets that take no slot, are for the account and admin.
	manage := path == "/relay/v1/keys" || isKey || (path == pathTargets && req.Method == http.MethodPost)
	cred, ok := r.api.authorize(w, req, manage)
	if !ok {
		return
	}
	switch {
	case path == "/relay/v1/whoami":
		writeJSON(w, http.StatusOK, whoami(cred))
	case path == pathWebhook:
		r.setWebhook(w, req, cred)
	case path == pathClientInfo:
		r.clientInfo(w, cred)
	case path == pathEvents:
		r.pull(w, req, cred)
	case path == pathTargets && req.Method == http.MethodGet:
		r.listTargets(w, cred)
	case path == pathTargets:
		r.postTarget(w, req, cred)
	case isTarget && req.Method == http.MethodPatch:
		r.patchTarget(w, req, cred, targetID)
	case isTarget:
		r.deleteTarget(w, req, cred, targetID)
	case req.Method == http.MethodGet:
		r.listKeys(w)
	case req.Method == http.MethodPost:
		r.issueKey(w, req)
	case req.Method == http.MethodPatch:
		r.updateKey(w, req, id)
	default:
		r.revokeKey(w, req, id)
	}
}

var errMethod = &apiError{
	status: http.StatusMethodNotAllowed, code: "METHOD_NOT_ALLOWED", text: "the endpoint does not take this method",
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

		return whoamiAnswer{Kind: "account", ID: ownerAccount, Name: ownerAccount, MaxTargets: &one}
	default:
		return whoamiAnswer{Kind: "admin", ID: ownerAdmin, Name: ownerAdmin}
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
	f, aerr := r.readKeyBody(w, req)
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
	f, aerr := r.readKeyBody(w, req)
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
	w.WriteHeader(http.StatusNoContent)
}

// readKeyBody reads the body of a key request, at most maxBodyBytes.
func (r *Relay) readKeyBody(w http.ResponseWriter, req *http.Request) (keyFields, *apiError) {
	data, err := bodyread.Read(w, req, maxBodyBytes, r.api.bodyTimeout)
	if err != nil {
		return keyFields{}, r.bodyError(err)
	}
	f, err := readKeyFields(data)
	if err != nil {
		return keyFields{}, fieldsError(err)
	}

	return f, nil
}

var errShuttingDown = &apiError{
	status: http.StatusServiceUnavailable, code: "SHUTTING_DOWN", text: "the relay is stopping",
}

// errBodyIncomplete is for a body that came too slowly and for one that
// broke off: relay/1 has one answer for both.
var errBodyIncomplete = &apiError{
	status: http.StatusRequestTimeout, code: "BAD_REQUEST", text: "the body did not arrive whole",
}

// bodyError is the answer to a body that could not be read.
func (r *Relay) bodyError(err error) *apiError {
	if bodyread.Status(err) == http.StatusRequestTimeout {
		r.reportError(errors.New("relay: request body read timed out"))

		return errBodyIncomplete
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return badRequest(fmt.Sprintf("the body is larger than %d bytes", maxBodyBytes))
	}

	return errBodyIncomplete
}

func badRequest(text string) *apiError {
	return &apiError{status: http.StatusBadRequest, code: "BAD_REQUEST", text: text}
}

// fieldsError is the answer to a body or filter the relay refuses. The
// error texts name fields, never values.
func fieldsError(err error) *apiError {
	if errors.Is(err, errBadFilter) {
		return &apiError{status: http.StatusBadRequest, code: "BAD_FILTER", text: answerText(err)}
	}

	return badRequest(answerText(err))
}

// answerText is err's text for an answer, without the text of the errors it
// wraps, "relay: bad filter: " and the like, which is for Go programs; an
// answer has errCode for that.
func answerText(err error) string {
	text := err.Error()
	for _, wrapped := range []error{errBadBody, errBadFilter, ErrInvalidKeyRequest, errBadURL, errAddressForbidden} {
		if errors.Is(err, wrapped) {
			text = strings.TrimPrefix(text, wrapped.Error()+": ")
		}
	}

	return text
}

// keyError is the answer to an error of a key method.
func (r *Relay) keyError(err error) *apiError {
	switch {
	case errors.Is(err, webhook.ErrShuttingDown):
		return errShuttingDown
	case errors.Is(err, errBadFilter), errors.Is(err, ErrInvalidKeyRequest), errors.Is(err, errBadBody):
		return fieldsError(err)
	case errors.Is(err, ErrKeyNotFound):
		return &apiError{status: http.StatusNotFound, code: "NOT_FOUND", text: "no such key"}
	case errors.Is(err, ErrTooManyKeys):
		return &apiError{status: http.StatusConflict, code: "TOO_MANY_KEYS", text: "the relay holds as many keys as it may"}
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
	// As net/http does by itself, unless the answer is flushed.
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
