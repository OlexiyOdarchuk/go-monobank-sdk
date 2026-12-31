package relay

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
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
	// nobody holds cannot make the relay call the bank often. A token the
	// bank accepted lately does not wait for it (knownFor).
	bankCheckInterval = 5 * time.Second
	// bankCheckTimeout bounds one call; the caller waits for it, also when
	// its own client has gone.
	bankCheckTimeout = 5 * time.Second
	// acceptedFor and refusedFor are how long the answer about a token is
	// kept, by the token's SHA-256.
	acceptedFor = 10 * time.Minute
	refusedFor  = time.Minute
	// profileFor is how long the bank's client-info of an accepted token
	// is kept: the bank allows one call per 60 s.
	profileFor = time.Minute
	// maxBankWait bounds how long the relay does not ask the bank, about a
	// token after an answer the bank could not give or about any after a
	// block page, whatever Retry-After the bank sent.
	maxBankWait = 5 * time.Minute
	// maxCheckCache bounds the answers kept.
	maxCheckCache = 1024
	// knownFor is how long a token the bank accepted is remembered, and
	// maxKnownTokens how many are; past it the oldest is forgotten.
	knownFor       = 24 * time.Hour
	maxKnownTokens = 1024
	// maxTokenLen bounds, in bytes, a value the bank is asked about.
	maxTokenLen = 128
)

// credKind is who sent a request.
type credKind int

const (
	credKey credKind = iota + 1
	credAdmin
	credAccount
)

// credential is an accepted X-Token: the kind, for a relay key a snapshot
// of it, and for the account's token the bank's client-info when the
// request is for it.
type credential struct {
	kind    credKind
	key     KeyInfo
	profile []byte
}

// LogValue implements [slog.LogValuer]: what the key may show, and
// whether there is a profile, which is personal data.
func (c credential) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("kind", int(c.kind)),
		slog.Any("key", c.key),
		slog.Bool("profile", c.profile != nil),
	)
}

// Format prints, for every verb, the masked view that
// [credential.LogValue] gives slog.
func (c credential) Format(s fmt.State, verb rune) { redact.Format(s, verb, c.LogValue()) }

// manages reports whether c may manage keys: the account and the admin.
func (c credential) manages() bool { return c.kind == credAdmin || c.kind == credAccount }

// AccountCheck switches on the check of the account's own monobank token
// ([APIOptions.AccountCheck]); without it the token is refused. The relay
// asks the bank's GET /personal/client-info with the value it got and
// accepts it when the answer's clientId is ClientID. It never stores or
// logs the value: the answer is kept by the value's SHA-256, 10 minutes
// for a token accepted and 1 minute for one refused. It asks the bank at
// most once per 5 s; a token the bank accepted in the last 24 hours, which
// the relay remembers in memory by its SHA-256, does not wait for that
// interval until the bank refuses it. Only 401 and 403 from the bank
// refuse a token, and of the 403 only one with a JSON body or with none:
// an HTML page, or another body that is not JSON, comes from what stands
// in front of the bank's API, such as a block of the relay's address, and
// says nothing about the token. When the relay may not ask yet, or the
// bank gives any other answer or none, a client-info without a clientId,
// with a top-level member twice or not in UTF-8 included, the request gets 503
// BANK_UNAVAILABLE with Retry-After, never 403. After such an answer the
// relay does not ask about the same token again for as long as the bank's
// Retry-After says, from 5 s to 5 minutes. After a 403 with a page it asks
// about no token for that long: an answer still kept applies, and every
// check that needs the bank, also of a token remembered from the last 24
// hours, gets 503 at once, with the time left in Retry-After. A check
// under way when the pause starts gets the bank's answer; if there is
// none, its Retry-After is at least the time left. No 503 BANK_UNAVAILABLE
// counts as a failed credential, and the relay still remembers the tokens
// the bank accepted. The relay asks the bank about tokens it does not
// remember at most once per 5 s in all; about a remembered one, only when
// no answer about it is kept and no wait above applies. A request that may
// not ask yet gets its 503 without a call. The bank's answer itself is kept
// in memory for 60 s, for GET /personal/client-info.
//
// A client that goes away while the bank is being asked does not end the
// call, which takes at most 5 s: its answer is kept and reported to OnError
// as any other. The client's own request is not served if the token was
// accepted after the request's context ended; net/http ends it on a
// disconnect only once the request's body has been read. A request whose
// context ends before the call starts none.
//
// A value that cannot be a monobank token, longer than 128 bytes or with a
// character other than A-Z a-z 0-9 - _ . ~ + / =, is refused (403) without
// asking the bank.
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
	// and sets X-Token itself; an authorizer in Options is replaced. A
	// limiter set with monobank.WithRateLimiter is not used: the relay has
	// its own limit of one check per 5 s, and a check neither waits for
	// the application's requests nor takes from their number. The one
	// exception is with [Options.Owner] set, also when ClientID is: until
	// the owner's clientId is known, a check first reads it through
	// Owner's own client, and so waits for that client's limiter.
	// Request and response hooks in Options see the value checked, in
	// X-Token: keep them from logging it. An invalid User-Agent or
	// base URL is reported to OnError as a configuration problem.
	// It neither rejects the token nor starts a bank block pause.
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
// toward the client address's limit. An address over it still gets in
// with a valid relay key, checked in memory as always, so a program does
// not lose its relay because others share its address; anything else
// from it gets 429 before it is looked at, without a bank call and
// without counting.
func (a *api) authenticate(req *http.Request) (credential, *apiError) {
	values := req.Header.Values(tokenHeader)
	if len(values) == 0 || (len(values) == 1 && values[0] == "") {
		return credential{}, errUnauthorized
	}
	slot, wait, ok := a.failures.begin(a.clientKey(req), time.Now())
	if !ok {
		if len(values) == 1 {
			if id, isKey := parseKey(values[0]); isKey {
				if info, valid := a.checkKey(id, values[0], time.Now()); valid {
					return credential{kind: credKey, key: info}, nil
				}
			}
		}

		return credential{}, &apiError{
			status: http.StatusTooManyRequests, code: "RATE_LIMITED",
			text: "too many failed credentials; try again later", retryAfter: wait,
		}
	}
	cred, aerr := a.recognize(req.Context(), values, req.URL.Path == pathClientInfo)
	a.failures.end(slot, aerr == errForbidden, time.Now())

	return cred, aerr
}

// recognize tells whose credential values holds. With profile, the
// account's token comes with the bank's client-info.
func (a *api) recognize(ctx context.Context, values []string, profile bool) (credential, *apiError) {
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
	if a.check != nil && possibleToken(v) {
		switch answer, wait := a.check.check(ctx, v, profile, a.report); answer.outcome {
		case checkAccepted:
			return credential{kind: credAccount, profile: answer.profile}, nil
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

// possibleToken reports whether v can be a monobank token: a value that
// cannot be one is refused without asking the bank. The characters are
// those of b64token in RFC 6750.
func possibleToken(v string) bool {
	if len(v) > maxTokenLen {
		return false
	}
	for i := range len(v) {
		c := v[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-_.~+/=", c) >= 0) {
			return false
		}
	}

	return true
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
	// mismatch gives one check the report of a ClientID that is not the
	// owner's. The check calls OnError after Do: until Do returns, every
	// other check that meets the mismatch waits, whatever its context.
	mismatch sync.Once
	client   monobank.Client
	// locks lets one check per token run at a time; the others then find
	// its answer in the cache.
	locks keylock.Map

	mu sync.Mutex
	// cache is nil once stop has been called.
	cache map[[sha256.Size]byte]cachedCheck
	// timers counts the timers in cache that have not run to their end.
	timers   sync.WaitGroup
	lastCall time.Time
	// pausedUntil is when the bank may be asked again after it answered
	// with a block page. Until then no token is asked about: the page is
	// about the relay's address, not about a token.
	pausedUntil time.Time
	// known are the tokens the bank accepted lately: a check of one does
	// not wait for the relay-wide interval, nor use it.
	known knownTokens
}

// knownTokens remembers, in memory only, the SHA-256 of tokens the bank
// accepted. The zero value is ready to use.
type knownTokens struct {
	byDigest map[[sha256.Size]byte]*list.Element
	// byAge holds knownToken values, the oldest first.
	byAge list.List
}

type knownToken struct {
	digest [sha256.Size]byte
	until  time.Time
}

// add remembers digest for knownFor, as the newest.
func (k *knownTokens) add(digest [sha256.Size]byte, now time.Time) {
	k.remove(digest)
	if k.byDigest == nil {
		k.byDigest = make(map[[sha256.Size]byte]*list.Element)
	}
	if len(k.byDigest) >= maxKnownTokens {
		if oldest, ok := k.byAge.Front().Value.(knownToken); ok {
			k.remove(oldest.digest)
		}
	}
	k.byDigest[digest] = k.byAge.PushBack(knownToken{digest: digest, until: now.Add(knownFor)})
}

func (k *knownTokens) remove(digest [sha256.Size]byte) {
	if e := k.byDigest[digest]; e != nil {
		k.byAge.Remove(e)
		delete(k.byDigest, digest)
	}
}

// has reports whether digest is remembered, and forgets it once its time
// is over.
func (k *knownTokens) has(digest [sha256.Size]byte, now time.Time) bool {
	e := k.byDigest[digest]
	if e == nil {
		return false
	}
	if t, ok := e.Value.(knownToken); !ok || !now.Before(t.until) {
		k.remove(digest)

		return false
	}

	return true
}

type cachedCheck struct {
	outcome checkOutcome
	until   time.Time
	// profile is the bank's client-info of an accepted token, for
	// profileFor; expiry then clears it, also when nobody asks again:
	// it is personal data.
	profile []byte
	expiry  *time.Timer
	// profileAfter is when the bank may be asked again for the profile of
	// a token still accepted, after an answer it could not give.
	profileAfter time.Time
}

// LogValue implements [slog.LogValuer]: everything but the profile.
func (e cachedCheck) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("outcome", int(e.outcome)),
		slog.Time("until", e.until),
		slog.Bool("profile", e.profile != nil),
	)
}

// Format prints, for every verb, the masked view that
// [cachedCheck.LogValue] gives slog.
func (e cachedCheck) Format(s fmt.State, verb rune) { redact.Format(s, verb, e.LogValue()) }

func newAccountCheck(c *AccountCheck, o *owner) (*accountCheck, error) {
	if c.ClientID == "" && o == nil {
		return nil, fmt.Errorf("%w: AccountCheck.ClientID is empty and there is no Options.Owner to read it", ErrInvalidAPIOptions)
	}
	// Both come last, so they replace what the application set.
	opts := append(slices.Clone(c.Options), monobank.WithAuth(auth.Public{}), monobank.WithRateLimiter(noLimiter{}))

	return &accountCheck{
		clientID: c.ClientID,
		owner:    o,
		client:   monobank.New(opts...),
		cache:    make(map[[sha256.Size]byte]cachedCheck),
	}, nil
}

// noLimiter takes the place of the application's limiter, which no option
// removes: [monobank.WithRateLimiter] ignores nil. The checks are limited
// by accountCheck.reserve.
type noLimiter struct{}

func (noLimiter) Wait(context.Context) error { return nil }

// check tells whether v is the account's token, and with profile gets the
// bank's client-info with it. For checkUnavailable it also returns how
// long to wait. What there is to report it reports holding no lock, so
// OnError may block or make another account-token request.
func (c *accountCheck) check(ctx context.Context, v string, profile bool, report func(error)) (cachedCheck, time.Duration) {
	e, wait, problem := c.checkOnce(ctx, v, profile)
	if problem != nil {
		report(problem)
		if e.outcome == checkUnavailable {
			// Another token's check may have started a pause meanwhile.
			wait = c.orPause(wait, time.Now())
		}
	}

	return e, wait
}

// checkOnce is check without the report: problem is what to report, if
// anything, once the token's lock is released.
func (c *accountCheck) checkOnce(ctx context.Context, v string, profile bool) (e cachedCheck, wait time.Duration, problem error) {
	unavailable := cachedCheck{outcome: checkUnavailable}
	digest := sha256.Sum256([]byte(v))
	if e, wait, ok := c.cached(digest, profile, time.Now()); ok {
		return e, wait, nil
	}
	unlock, err := c.locks.Lock(ctx, string(digest[:]))
	if err != nil {
		return unavailable, bankCheckInterval, nil
	}
	defer unlock()
	if e, wait, ok := c.cached(digest, profile, time.Now()); ok {
		return e, wait, nil
	}
	want, ok, problem := c.accountID(ctx)
	if !ok {
		return unavailable, c.orPause(bankCheckInterval, time.Now()), problem
	}
	if ctx.Err() != nil {
		// The client went away before the call, which does not follow ctx:
		// do not start it for nobody.
		return unavailable, c.orPause(bankCheckInterval, time.Now()), nil
	}
	if wait := c.reserve(digest, time.Now()); wait > 0 {
		return unavailable, wait, nil
	}
	e.outcome, e.profile, wait, problem = c.ask(ctx, v, want)
	c.store(digest, e, wait, time.Now())
	if e.outcome == checkAccepted && ctx.Err() != nil {
		// The answer is kept for the next check, but a request nobody waits
		// for any more is not served: it may be for a change.
		e, wait = unavailable, bankCheckInterval
	}
	if e.outcome == checkUnavailable {
		wait = c.orPause(wait, time.Now())
	}

	return e, wait, problem
}

// pause holds back every bank call for wait after a block page that came
// at now. A pause already running that ends later stays.
func (c *accountCheck) pause(wait time.Duration, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if until := now.Add(wait); until.After(c.pausedUntil) {
		c.pausedUntil = until
	}
}

// orPause returns wait, or how long the pause still lasts when that is
// longer: another token's check may have started one meanwhile.
func (c *accountCheck) orPause(wait time.Duration, now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()

	return max(wait, c.pausedUntil.Sub(now))
}

// cached returns the answer kept about a token, which applies during a
// pause too. When there is none and the bank may not be asked now, it
// returns checkUnavailable and how long until it may be: until the pause
// is over, or longer when the token itself is held back for longer. ok is
// false when the bank is to be asked. With profile, an accepted token
// whose profile is gone is asked about again.
func (c *accountCheck) cached(digest [sha256.Size]byte, profile bool, now time.Time) (e cachedCheck, wait time.Duration, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	wait = c.pausedUntil.Sub(now)
	e, kept := c.cache[digest]
	if kept && !now.Before(e.until) {
		c.forget(digest)
		kept = false
	}
	switch {
	case !kept:
	case e.outcome == checkUnavailable:
		wait = max(wait, e.until.Sub(now))
	case profile && e.outcome == checkAccepted && e.profile == nil:
		wait = max(wait, e.profileAfter.Sub(now))
	default:
		return e, 0, true
	}
	if wait > 0 {
		return cachedCheck{outcome: checkUnavailable}, wait, true
	}

	return cachedCheck{}, 0, false
}

// forget removes the answer kept about a token; c.mu is held.
func (c *accountCheck) forget(digest [sha256.Size]byte) {
	if t := c.cache[digest].expiry; t != nil && t.Stop() {
		c.timers.Done()
	}
	delete(c.cache, digest)
}

// store keeps an answer about a token. An answer that the bank could not
// give is kept for wait only, and changes nothing in what is known about
// the token: one accepted before stays accepted.
func (c *accountCheck) store(digest [sha256.Size]byte, e cachedCheck, wait time.Duration, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache == nil {
		return
	}
	if old, ok := c.cache[digest]; ok && e.outcome == checkUnavailable &&
		old.outcome == checkAccepted && now.Before(old.until) {
		old.profileAfter = now.Add(wait)
		c.cache[digest] = old

		return
	}
	c.forget(digest)
	if len(c.cache) >= maxCheckCache {
		for k, old := range c.cache {
			if !now.Before(old.until) {
				c.forget(k)
			}
		}
	}
	if len(c.cache) >= maxCheckCache {
		// Still full of live answers: drop any one. Each answer took a
		// bank call, at most one per 5 s, so this is rare.
		for k := range c.cache {
			c.forget(k)

			break
		}
	}
	ttl := wait
	switch e.outcome {
	case checkAccepted:
		ttl = acceptedFor
		c.known.add(digest, now)
	case checkRefused:
		ttl = refusedFor
		c.known.remove(digest)
	case checkUnavailable:
	}
	e.until = now.Add(ttl)
	if e.profile != nil {
		c.timers.Add(1)
		var timer *time.Timer
		timer = time.AfterFunc(profileFor, func() {
			defer c.timers.Done()
			c.mu.Lock()
			defer c.mu.Unlock()
			// Unless a later answer took its place.
			if kept, ok := c.cache[digest]; ok && kept.expiry == timer {
				kept.profile, kept.expiry = nil, nil
				c.cache[digest] = kept
			}
		})
		e.expiry = timer
	}
	c.cache[digest] = e
}

// stop drops the answers kept, and waits for a timer callback in
// progress. Nothing is kept from then on.
func (c *accountCheck) stop() {
	c.mu.Lock()
	for digest := range c.cache {
		c.forget(digest)
	}
	c.cache = nil
	c.mu.Unlock()
	c.timers.Wait()
}

// reserve takes the relay's next bank call, or returns how long until it
// may. A pause that began after cached looked holds back every token.
// Otherwise a token the bank accepted lately needs no turn, so tokens
// nobody holds do not keep the owner waiting. How often the bank is asked
// about it is limited by its lock and by the answer kept in cache: acceptedFor
// when accepted, at least bankCheckInterval when the bank could not
// answer.
func (c *accountCheck) reserve(digest [sha256.Size]byte, now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait := c.pausedUntil.Sub(now); wait > 0 {
		return wait
	}
	if c.known.has(digest, now) {
		return 0
	}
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
// ClientID; problem is then what the caller is to report, if anything.
func (c *accountCheck) accountID(ctx context.Context) (id string, ok bool, problem error) {
	if c.owner == nil {
		return c.clientID, true, nil
	}
	ctx, cancel := context.WithTimeout(ctx, bankCheckTimeout)
	defer cancel()
	id, ok, problem = c.owner.clientID(ctx)
	if !ok {
		return "", false, problem
	}
	if c.clientID != "" && subtle.ConstantTimeCompare([]byte(id), []byte(c.clientID)) != 1 {
		c.mismatch.Do(func() {
			problem = errors.New("relay: AccountCheck.ClientID is not the clientId of Options.Owner; " +
				"account tokens are refused")
		})

		return "", false, problem
	}

	return id, true, nil
}

// ask calls the bank's client-info with v as the token, and accepts it
// when the answer's clientId is want; it then returns the answer too.
// problem is what the caller is to report, if anything. The end of ctx does
// not end the call, only bankCheckTimeout does: the answer, and how long to
// wait after it, count for the later checks too.
func (c *accountCheck) ask(ctx context.Context, v, want string) (
	outcome checkOutcome, profile []byte, wait time.Duration, problem error,
) {
	ctx, cancel := context.WithTimeout(noretry.With(context.WithoutCancel(ctx)), bankCheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(errcode.Strict(ctx), http.MethodGet, "/personal/client-info", http.NoBody)
	if err != nil {
		return checkUnavailable, nil, bankCheckInterval, nil
	}
	req.Header.Set(tokenHeader, v)
	var body []byte
	// APIError has no headers: a hook on a copy of the client, for this
	// call only, reads the one that is needed.
	client, html := c.client, false
	client.ChainResponseHook(func(resp *http.Response, _ error) {
		html = resp != nil && isHTML(resp.Header)
	})
	err = client.Do(req, &body, http.StatusOK)
	var apiErr *monobank.APIError
	switch {
	case err == nil:
	case errors.Is(err, monobank.ErrInvalidUserAgent):
		return checkUnavailable, nil, bankCheckInterval, errors.New("relay: AccountCheck.Options: invalid User-Agent")
	case errors.Is(err, monobank.ErrInsecureBaseURL):
		return checkUnavailable, nil, bankCheckInterval, errors.New("relay: AccountCheck.Options: insecure base URL")
	case errors.Is(err, monobank.ErrInvalidURL):
		return checkUnavailable, nil, bankCheckInterval, errors.New("relay: AccountCheck.Options: invalid base URL")
	case errors.As(err, &apiErr):
		// Only 401 and 403 say the token is not valid. Any other answer (a
		// 404 from a wrong base URL, a 400, a redirect, 429, 5xx) tells
		// nothing about the token, nor does a 403 with a page: the bank's
		// edge sends it when it blocks an address. A 403 with no body has
		// nothing to tell it from a refusal, so it is one.
		s := apiErr.StatusCode
		wait = min(max(apiErr.RetryAfter, bankCheckInterval), maxBankWait)
		page := s == http.StatusForbidden && (html || !jsonOrEmpty(jsonfield.WithoutMark(apiErr.Body)))
		switch {
		case page:
			// Before the report, so that a slow OnError lets no check through.
			c.pause(wait, time.Now())
			problem = errors.New("relay: the bank could not check an account token: HTTP 403 with a page, not an answer of its API")
		case s == http.StatusUnauthorized || s == http.StatusForbidden:
			return checkRefused, nil, 0, nil
		default:
			problem = fmt.Errorf("relay: the bank could not check an account token: HTTP %d", s)
		}

		return checkUnavailable, nil, wait, problem
	default:
		// The error is not reported as it is: it may hold the request.
		return checkUnavailable, nil, bankCheckInterval,
			errors.New("relay: the bank could not be reached to check an account token")
	}
	body = jsonfield.WithoutMark(body)
	root, ok := eventjson.Read(body)
	if ok && (!utf8.Valid(body) || repeatsMember(root)) {
		// JSON readers differ in what they make of such a body, so the
		// relay does not pick one reading of it.
		return checkUnavailable, nil, bankCheckInterval,
			errors.New("relay: the bank's client-info answer has a member twice or is not UTF-8")
	}
	id, isString := eventjson.Once(root, "clientId").(string)
	if !ok || !isString {
		return checkUnavailable, nil, bankCheckInterval,
			errors.New("relay: the bank's client-info answer has no clientId")
	}
	if subtle.ConstantTimeCompare([]byte(id), []byte(want)) == 1 {
		return checkAccepted, body, 0, nil
	}

	return checkRefused, nil, 0, nil
}

// repeatsMember reports whether v is an object with a member more than once.
func repeatsMember(v any) bool {
	o, _ := v.(eventjson.Object)
	seen := make(map[string]struct{}, len(o))
	for _, m := range o {
		seen[m.Key] = struct{}{}
	}

	return len(seen) != len(o)
}

// isHTML reports whether h names an HTML body, with any parameters.
func isHTML(h http.Header) bool {
	mediaType, _, _ := strings.Cut(h.Get("Content-Type"), ";")

	return strings.EqualFold(strings.TrimSpace(mediaType), "text/html")
}

// jsonOrEmpty reports whether body may be an answer of the bank's API: it
// is JSON, or there is none.
func jsonOrEmpty(body []byte) bool {
	return len(bytes.TrimSpace(body)) == 0 || json.Valid(body)
}
