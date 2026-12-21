package relay

import (
	"container/list"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keylock"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

const (
	// tokenHeader carries every credential, as it carries the token at
	// the bank, so a monobank SDK talks to a relay unchanged.
	tokenHeader = "X-Token"

	// failureLimit failed credentials per failureWindow from one client
	// address; past it the address gets 429.
	failureLimit  = 10
	failureWindow = time.Minute
	// maxFailureClients bounds the addresses the limiter remembers. When
	// it is full, the address whose last failure is oldest is forgotten.
	maxFailureClients = 10_000

	// bankCheckInterval is the relay's own limit on asking the bank about
	// account tokens: one call per 5 s for the whole relay, so tokens
	// nobody holds cannot make the relay call the bank often.
	bankCheckInterval = 5 * time.Second
	// bankCheckTimeout bounds one call; the caller waits for it.
	bankCheckTimeout = 5 * time.Second
	// acceptedFor and refusedFor are how long the answer about a token is
	// kept, by the token's SHA-256.
	acceptedFor = 10 * time.Minute
	refusedFor  = time.Minute
	// maxCheckCache bounds the answers kept.
	maxCheckCache = 1024
)

// credKind is who sent a request.
type credKind int

const (
	credKey credKind = iota + 1
	credAdmin
	credAccount
)

// credential is an accepted X-Token: the kind, and for a relay key a
// snapshot of it.
type credential struct {
	profile []byte
	kind    credKind
	key     KeyInfo
}

// manages reports whether c may manage keys: the account and the admin.
func (c credential) manages() bool { return c.kind == credAdmin || c.kind == credAccount }

// AccountCheck switches on the check of the account's own monobank token
// ([APIOptions.AccountCheck]); without it the token is refused. The relay
// asks the bank's GET /personal/client-info with the value it got and
// accepts it when the answer's clientId is ClientID. It never stores or
// logs the value: the answer is kept by the value's SHA-256, 10 minutes
// for a token accepted and 1 minute for one refused. It asks the bank at
// most once per 5 s. Only 401 and 403 from the bank refuse a token; when
// the relay may not ask yet, or the bank gives any other answer or none,
// the request gets 503 BANK_UNAVAILABLE with Retry-After, never 403, and
// nothing is kept.
//
// [AccountCheck.LogValue] and [AccountCheck.Format] mask the ClientID.
type AccountCheck struct {
	// ClientID is the clientId of the relay's own account, as
	// personal.Client.ClientInfo reads it (bank.ClientInfo.ID). When it
	// is empty, the relay reads it with [Options.Owner] at the first
	// check; without Owner it is required. When both are set, the relay
	// reads Owner's clientId too, and while the two differ every account
	// token is refused (503, reported to OnError): a relay must not
	// accept the token of an account it does not serve.
	ClientID string
	// Options configure the client that calls the bank: a base URL, an
	// HTTP client. The relay sends each request once, without retries,
	// and sets X-Token itself; an authorizer in Options is replaced.
	// Request and response hooks in Options see the value checked, in
	// X-Token: keep them from logging it.
	Options []monobank.Option
}

// LogValue implements [slog.LogValuer]: the client id masked, and how
// many options there are.
func (c AccountCheck) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("clientId", redact.ID(c.ClientID)),
		slog.Int("options", len(c.Options)),
	)
}

// Format prints, for every verb, the masked view that
// [AccountCheck.LogValue] gives slog.
func (c AccountCheck) Format(s fmt.State, verb rune) { redact.Format(s, verb, c.LogValue()) }

// apiError is an answer of the API other than 2xx.
type apiError struct {
	status     int
	code       string
	text       string
	retryAfter time.Duration
}

func (e *apiError) Error() string { return e.code + ": " + e.text }

var (
	errUnauthorized = &apiError{status: http.StatusUnauthorized, code: "UNAUTHORIZED", text: "X-Token is missing"}
	errForbidden    = &apiError{status: http.StatusForbidden, code: "FORBIDDEN", text: "the credential is not accepted"}
	errNotAllowed   = &apiError{status: http.StatusForbidden, code: "FORBIDDEN", text: "the credential may not do this"}
)

// authenticate recognizes the X-Token of req, in the order of relay/1: a
// relay key, the admin secret, the account's token. A failure counts
// toward the client address's limit; an address over it gets 429 before
// its credential is looked at.
func (a *api) authenticate(req *http.Request) (credential, *apiError) {
	values := req.Header.Values(tokenHeader)
	if len(values) == 0 || (len(values) == 1 && values[0] == "") {
		return credential{}, errUnauthorized
	}
	slot, wait, ok := a.failures.begin(a.clientKey(req), time.Now())
	if !ok {
		return credential{}, &apiError{
			status: http.StatusTooManyRequests, code: "RATE_LIMITED",
			text: "too many failed credentials; try again later", retryAfter: wait,
		}
	}
	cred, aerr := a.identify(req.Context(), values, req.URL.Path == "/personal/client-info")
	a.failures.end(slot, aerr == errForbidden, time.Now())

	return cred, aerr
}

func (a *api) recognize(ctx context.Context, values []string) (credential, *apiError) {
	return a.identify(ctx, values, false)
}
func (a *api) identify(ctx context.Context, values []string, profile bool) (credential, *apiError) {
	if len(values) != 1 {
		return credential{}, errForbidden
	}
	v := values[0]
	if id, ok := parseKey(v); ok {
		info, ok := a.checkKey(id, v, time.Now())
		if !ok {
			return credential{}, errForbidden
		}

		return credential{kind: credKey, key: info}, nil
	}
	if a.admin != nil {
		d := sha256.Sum256([]byte(v))
		// Digests of equal length: the comparison tells nothing about the
		// secret's length either.
		if subtle.ConstantTimeCompare(d[:], a.admin[:]) == 1 {
			return credential{kind: credAdmin}, nil
		}
	}
	if a.check != nil {
		switch result, wait := a.check.check(ctx, v, a.report, profile); result.outcome {
		case checkAccepted:
			return credential{kind: credAccount, profile: result.profile}, nil
		case checkUnavailable:
			return credential{}, &apiError{
				status: http.StatusServiceUnavailable, code: "BANK_UNAVAILABLE",
				text: "the bank could not check the token now; try again later", retryAfter: wait,
			}
		case checkRefused:
		}
	}

	return credential{}, errForbidden
}

// noDigest stands in for the digest of a key id the relay does not hold,
// so the comparison is made all the same.
var noDigest [sha256.Size]byte

// checkKey reports whether v, in the relay-key form with the given id, is
// a key the relay holds and that has not expired, and returns it.
func (a *api) checkKey(id, v string, now time.Time) (KeyInfo, bool) {
	d := sha256.Sum256([]byte(v))
	a.mu.RLock()
	defer a.mu.RUnlock()
	k := a.keys[id]
	want := &noDigest
	if k != nil {
		want = &k.digest
	}
	match := subtle.ConstantTimeCompare(d[:], want[:]) == 1
	if k == nil || !match || k.expired(now) {
		return KeyInfo{}, false
	}
	k.lastUsed.Store(now.Unix())

	return k.info(), true
}

// clientKey is the counter of req's client in the failure limiter: its
// address, an IPv6 address by its /64, "unknown@<proxy>" for a client
// whose trusted proxy named it in a form that is not an address, or ""
// when the direct peer itself is not an address (all such requests share
// one counter).
func (a *api) clientKey(req *http.Request) string {
	addr, via, ok := a.clientAddr(req)
	if !ok {
		if via.IsValid() {
			return "unknown@" + via.String()
		}

		return ""
	}
	if addr.Is6() {
		p, err := addr.Prefix(64)
		if err != nil {
			return ""
		}

		return p.String()
	}

	return addr.String()
}

// clientAddr is the address of req's client: the direct peer, or, when
// the peer is a trusted proxy, the right-most address in X-Forwarded-For
// that is not a trusted proxy. A hop may carry a port ("1.2.3.4:5678",
// "[2001:db8::1]:443"). When the client cannot be told, ok is false and
// via is the trusted proxy that named it (invalid when the direct peer is
// not an address): a hop such as "unknown" is then counted per proxy,
// apart from every other client.
func (a *api) clientAddr(req *http.Request) (addr, via netip.Addr, ok bool) {
	peer, ok := parseAddr(req.RemoteAddr)
	if !ok {
		return netip.Addr{}, netip.Addr{}, false
	}
	if !a.trusted(peer) {
		return peer, netip.Addr{}, true
	}
	var hops []string
	for _, v := range req.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	last := peer
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parseAddr(strings.TrimSpace(hops[i]))
		if !ok {
			return netip.Addr{}, last, false
		}
		if !a.trusted(hop) {
			return hop, netip.Addr{}, true
		}
		last = hop
	}

	// Every hop is a trusted proxy: the left-most one is the client.
	return last, netip.Addr{}, true
}

func (a *api) trusted(addr netip.Addr) bool {
	return slices.ContainsFunc(a.trustedProxies, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// parseAddr reads an address with or without a port: "ip:port",
// "[ipv6]:port", or a bare IP.
func parseAddr(s string) (netip.Addr, bool) {
	var addr netip.Addr
	if ap, err := netip.ParseAddrPort(s); err == nil {
		addr = ap.Addr()
	} else if ip, err := netip.ParseAddr(s); err == nil {
		addr = ip
	} else {
		return netip.Addr{}, false
	}

	return addr.Unmap().WithZone(""), true
}

// failureLimiter counts failed credentials per client. An attempt is
// counted while it is checked, so parallel attempts cannot pass the
// limit together; one that succeeds is then taken back.
//
// It holds only clients with an attempt in progress or a failure in the
// last minute: a client whose attempts all succeeded takes no room. The
// clients with failures are kept in the order of their last failure, so
// when the table is full the one whose last failure is oldest makes room,
// without a scan of the table.
type failureLimiter struct {
	mu      sync.Mutex
	clients map[string]*failures
	// byLastFailure holds the clients with failures, oldest last failure
	// first.
	byLastFailure list.List
}

type failures struct {
	key     string
	times   []time.Time // within the window, oldest first
	pending int
	// elem is the client's place in byLastFailure; nil without failures.
	elem *list.Element
}

// evictScan bounds how many clients with an attempt in progress a full
// table steps over to find one to evict.
const evictScan = 16

// begin starts an attempt of client and returns the counter it is
// counted in, for end. It returns false and how long to wait when the
// counter has used its limit.
func (l *failureLimiter) begin(client string, now time.Time) (slot string, wait time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.clients == nil {
		l.clients = make(map[string]*failures)
	}
	f := l.clients[client]
	if f == nil {
		if len(l.clients) >= maxFailureClients {
			l.evict()
		}
		// When every client in the table has an attempt in progress, the
		// table grows past its bound by those attempts, which end soon.
		f = &failures{key: client}
		l.clients[client] = f
	}
	l.expire(f, now)
	if len(f.times)+f.pending >= failureLimit {
		wait = time.Second
		if len(f.times) > 0 {
			wait = max(f.times[0].Add(failureWindow).Sub(now), time.Second)
		}

		return client, wait, false
	}
	f.pending++

	return client, 0, true
}

// end finishes an attempt begin let through, in the counter begin
// returned.
func (l *failureLimiter) end(slot string, failed bool, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.clients[slot]
	if f == nil || f.pending == 0 {
		return
	}
	f.pending--
	if failed {
		f.times = append(f.times, now)
		if f.elem == nil {
			f.elem = l.byLastFailure.PushBack(f)
		} else {
			l.byLastFailure.MoveToBack(f.elem)
		}
	}
	l.expire(f, now)
	l.dropIfIdle(f)
}

// expire forgets f's failures older than the window.
func (l *failureLimiter) expire(f *failures, now time.Time) {
	i := 0
	for i < len(f.times) && !now.Before(f.times[i].Add(failureWindow)) {
		i++
	}
	f.times = f.times[i:]
	if len(f.times) == 0 && f.elem != nil {
		l.byLastFailure.Remove(f.elem)
		f.elem = nil
	}
}

// dropIfIdle removes f when it holds nothing.
func (l *failureLimiter) dropIfIdle(f *failures) {
	if len(f.times) == 0 && f.pending == 0 {
		delete(l.clients, f.key)
	}
}

// evict removes the client whose last failure is oldest and that has no
// attempt in progress, looking at no more than evictScan clients.
func (l *failureLimiter) evict() {
	e := l.byLastFailure.Front()
	for range evictScan {
		if e == nil {
			return
		}
		f, _ := e.Value.(*failures)
		if f != nil && f.pending == 0 {
			l.byLastFailure.Remove(e)
			delete(l.clients, f.key)

			return
		}
		e = e.Next()
	}
}

type checkOutcome int

const (
	checkAccepted checkOutcome = iota + 1
	checkRefused
	checkUnavailable
)

// accountCheck is the state of the account-token check.
type accountCheck struct {
	// clientID is AccountCheck.ClientID, "" to take the owner's.
	clientID string
	// owner reads the owner's clientId; nil without Options.Owner.
	owner *owner
	// mismatch reports, once, a ClientID that is not the owner's.
	mismatch sync.Once
	client   monobank.Client
	// locks lets one check per token run at a time; the others then find
	// its answer in the cache.
	locks keylock.Map

	mu       sync.Mutex
	cache    map[[sha256.Size]byte]cachedCheck
	timers   sync.WaitGroup
	lastCall time.Time
}

type cachedCheck struct {
	profile    []byte
	timer      *time.Timer
	freshUntil time.Time
	outcome    checkOutcome
	until      time.Time
}

func newAccountCheck(c *AccountCheck, o *owner) (*accountCheck, error) {
	if c.ClientID == "" && o == nil {
		return nil, fmt.Errorf("%w: AccountCheck.ClientID is empty and there is no Options.Owner to read it", ErrInvalidAPIOptions)
	}
	opts := append(slices.Clone(c.Options), monobank.WithAuth(auth.Public{}))

	return &accountCheck{
		clientID: c.ClientID,
		owner:    o,
		client:   monobank.New(opts...),
		cache:    make(map[[sha256.Size]byte]cachedCheck),
	}, nil
}

// check tells whether v is the account's token. For checkUnavailable it
// also returns how long to wait.
func (c *accountCheck) check(ctx context.Context, v string, report func(error), profile bool) (cachedCheck, time.Duration) {
	digest := sha256.Sum256([]byte(v))
	if o, ok := c.cached(digest, time.Now(), profile); ok {
		return o, 0
	}
	unlock, err := c.locks.Lock(ctx, string(digest[:]))
	if err != nil {
		return cachedCheck{outcome: checkUnavailable}, bankCheckInterval
	}
	defer unlock()
	if o, ok := c.cached(digest, time.Now(), profile); ok {
		return o, 0
	}
	want, ok := c.accountID(ctx, report)
	if !ok {
		return cachedCheck{outcome: checkUnavailable}, bankCheckInterval
	}
	if wait := c.reserve(time.Now()); wait > 0 {
		return cachedCheck{outcome: checkUnavailable}, wait
	}
	var o cachedCheck
	outcome, wait := c.ask(ctx, v, want, report, &o.profile)
	o.outcome = outcome
	c.store(digest, o, time.Now())

	return o, wait
}

func (c *accountCheck) cached(digest [sha256.Size]byte, now time.Time, profile bool) (cachedCheck, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[digest]
	if !ok {
		return cachedCheck{}, false
	}
	if !now.Before(e.until) {
		delete(c.cache, digest)

		return cachedCheck{}, false
	}

	if e.outcome == checkAccepted && !now.Before(e.freshUntil) {
		e.profile = nil
		c.cache[digest] = e
		if profile {
			return cachedCheck{}, false
		}
	}
	return e, true
}

// store keeps an answer about a token. An answer that the bank could not
// give is never kept: the next request asks again.
func (c *accountCheck) store(digest [sha256.Size]byte, o cachedCheck, now time.Time) {
	if o.outcome != checkAccepted && o.outcome != checkRefused {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache == nil {
		return
	}
	if len(c.cache) >= maxCheckCache {
		for k, e := range c.cache {
			if !now.Before(e.until) {
				delete(c.cache, k)
			}
		}
	}
	if len(c.cache) >= maxCheckCache {
		// Still full of live answers: drop any one. Each answer took a
		// bank call, at most one per 5 s, so this is rare.
		for k := range c.cache {
			delete(c.cache, k)

			break
		}
	}
	ttl := refusedFor
	if o.outcome == checkAccepted {
		ttl = acceptedFor
	}
	o.until = now.Add(ttl)
	o.freshUntil = now.Add(time.Minute)
	if o.profile != nil {
		// Discard personal data even if the token is never presented again.
		// Capture only the deadline, never the profile or token.
		until := o.freshUntil
		c.timers.Add(1)
		o.timer = time.AfterFunc(time.Until(until), func() {
			defer c.timers.Done()
			c.mu.Lock()
			defer c.mu.Unlock()
			if entry, ok := c.cache[digest]; ok && entry.freshUntil.Equal(until) {
				entry.profile = nil
				entry.timer = nil
				c.cache[digest] = entry
			}
		})
	}
	c.cache[digest] = o
}

// stop drops cached profiles and joins expiry callbacks before Shutdown returns.
func (c *accountCheck) stop() {
	c.mu.Lock()
	for _, entry := range c.cache {
		if entry.timer != nil && entry.timer.Stop() {
			c.timers.Done()
		}
	}
	c.cache = nil
	c.mu.Unlock()
	c.timers.Wait()
}

// reserve takes the relay's next bank call, or returns how long until it
// may.
func (c *accountCheck) reserve(now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lastCall.IsZero() {
		if wait := c.lastCall.Add(bankCheckInterval).Sub(now); wait > 0 {
			return wait
		}
	}
	c.lastCall = now

	return 0
}

// accountID is the clientId a token must have: ClientID, or the owner's.
// ok is false when the owner's cannot be read now, or differs from
// ClientID.
func (c *accountCheck) accountID(ctx context.Context, report func(error)) (string, bool) {
	if c.owner == nil {
		return c.clientID, true
	}
	ctx, cancel := context.WithTimeout(ctx, bankCheckTimeout)
	defer cancel()
	id, ok := c.owner.clientID(ctx, report)
	if !ok {
		return "", false
	}
	if c.clientID != "" && subtle.ConstantTimeCompare([]byte(id), []byte(c.clientID)) != 1 {
		c.mismatch.Do(func() {
			report(errors.New("relay: AccountCheck.ClientID is not the clientId of Options.Owner; " +
				"account tokens are refused"))
		})

		return "", false
	}

	return id, true
}

// ask calls the bank's client-info with v as the token, and accepts it
// when the answer's clientId is want.
func (c *accountCheck) ask(ctx context.Context, v, want string, report func(error), profile *[]byte) (checkOutcome, time.Duration) {
	ctx, cancel := context.WithTimeout(noretry.With(ctx), bankCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/personal/client-info", http.NoBody)
	if err != nil {
		return checkUnavailable, bankCheckInterval
	}
	req.Header.Set(tokenHeader, v)
	var body []byte
	err = c.client.Do(req, &body, http.StatusOK)
	var apiErr *monobank.APIError
	switch {
	case err == nil:
	case errors.As(err, &apiErr):
		// Only 401 and 403 say the token is not valid. Any other answer (a
		// 404 from a wrong base URL, a 400, a redirect, 429, 5xx) tells
		// nothing about the token.
		s := apiErr.StatusCode
		if s == http.StatusUnauthorized || s == http.StatusForbidden {
			return checkRefused, 0
		}
		report(fmt.Errorf("relay: the bank could not check an account token: HTTP %d", s))

		return checkUnavailable, max(apiErr.RetryAfter, bankCheckInterval)
	default:
		// The error is not reported as it is: it may hold the request.
		report(errors.New("relay: the bank could not be reached to check an account token"))

		return checkUnavailable, bankCheckInterval
	}
	root, ok := eventjson.Read(body)
	id, isString := eventjson.Once(root, "clientId").(string)
	if !ok || !isString {
		report(errors.New("relay: the bank's client-info answer has no clientId"))

		return checkUnavailable, bankCheckInterval
	}
	if subtle.ConstantTimeCompare([]byte(id), []byte(want)) == 1 {
		*profile = body
		return checkAccepted, 0
	}

	return checkRefused, 0
}
