package monobank

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
)

const defaultBaseURL = "https://api.monobank.ua"

// Option configures [Client]. Pass it to [New] (and likewise to
// sub-package factories — [personal.New], [bank.New] etc., which
// forward options to New). Additive design: new options are added
// without breaking existing call sites.
type Option func(*Client)

// WithHTTPClient sets a custom *http.Client (handy for timeouts,
// custom transports, proxies). nil or omission falls back to the
// built-in client: the settings of [http.DefaultTransport] with 10 seconds
// to connect and 60 seconds for an attempt as a whole. A change made to
// http.DefaultTransport in place after the first call is not followed: put
// another transport there, or pass a client of your own.
//
// The timeout of httpClient is used as it is, so &http.Client{} means no
// timeout; to change only the timeout, pass &http.Client{Timeout: d}.
//
// The SDK keeps a copy of httpClient with CheckRedirect replaced, and
// leaves httpClient itself unchanged: no monobank endpoint redirects,
// so the SDK does not follow redirects, and a 3xx answer is returned
// as an [*APIError]. A Location that cannot be parsed is dropped from it.
func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) {
		if httpClient == nil {
			return
		}
		c.http = noRedirectCopy(httpClient)
	}
}

// noRedirect is the CheckRedirect of every *http.Client the SDK uses:
// no monobank endpoint redirects, so a request stops at the first
// answer.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// noRedirectCopy returns a copy of h with CheckRedirect set to
// [noRedirect]; h itself is not modified.
func noRedirectCopy(h *http.Client) *http.Client {
	cp := *h
	cp.CheckRedirect = noRedirect

	return &cp
}

// WithHTTPDoer accepts any [HTTPDoer]. Useful for plugging in
// middleware (circuit breakers, custom transports, test fakes).
// nil is ignored.
//
// An *http.Client passed here is treated as by [WithHTTPClient]: the
// SDK keeps a copy that does not follow redirects. For any other
// HTTPDoer the redirect policy is the caller's: if d wraps an
// *http.Client, give it a CheckRedirect that returns
// [http.ErrUseLastResponse].
func WithHTTPDoer(d HTTPDoer) Option {
	return func(c *Client) {
		if d == nil {
			return
		}
		if hc, ok := d.(*http.Client); ok {
			if hc == nil {
				return
			}
			c.http = noRedirectCopy(hc)

			return
		}
		c.http = d
	}
}

// WithRoundTripper installs a custom [http.RoundTripper] without
// touching the rest of the embedded *http.Client settings (timeout,
// Cookie jar). The client still does not follow redirects, as with
// [WithHTTPClient]. This is the standard middleware
// slot: OpenTelemetry / Datadog / Prometheus / custom auth-refresh
// or circuit-breaker logic that does not require rewriting the whole
// HTTP stack.
//
//	type loggingRT struct{ next http.RoundTripper }
//	func (l loggingRT) RoundTrip(r *http.Request) (*http.Response, error) {
//	    log.Println("→", r.Method, r.URL.Path)
//	    return l.next.RoundTrip(r)
//	}
//
//	cli := personal.New(token, monobank.WithRoundTripper(
//	    loggingRT{next: http.DefaultTransport},
//	))
//
// Compose by ordinary wrapping: build the middleware chain from the
// outside in, or via a helper function. nil is ignored.
//
// Option order: [WithRoundTripper] MUST come AFTER [WithHTTPClient]
// (otherwise WithHTTPClient overwrites the transport). If you pass
// your own http.Client that already has the right Transport, use
// [WithHTTPClient] alone, without [WithRoundTripper].
func WithRoundTripper(rt http.RoundTripper) Option {
	return func(c *Client) {
		if rt == nil {
			return
		}
		// If c.http is a standard *http.Client, clone it and replace
		// Transport. Otherwise build a new client with the default
		// timeout, as New does.
		if hc, ok := c.http.(*http.Client); ok && hc != nil {
			cloned := noRedirectCopy(hc)
			cloned.Transport = rt
			c.http = cloned

			return
		}
		c.http = &http.Client{Transport: rt, CheckRedirect: noRedirect, Timeout: transport.Timeout}
	}
}

// WithAuth attaches an [auth.Authorizer] to the client. Sub-packages
// (personal, corporate, business, acquiring) use it to plug in their
// authorization scheme (X-Token, ECDSA signature, etc.). nil is
// ignored — the default stays [auth.Public] (no authorization).
func WithAuth(a auth.Authorizer) Option {
	return func(c *Client) {
		if a == nil {
			return
		}
		c.auth = &a
	}
}

// WithLogger attaches a *slog.Logger to the client. When set, the
// SDK logs:
//
//   - Debug "monobank: sending request" — before every HTTP call
//     (method, url).
//   - Debug "monobank: http response" — successful response (method,
//     url, status, duration).
//   - Warn "monobank: http error" — transport failure (method, url,
//     duration, err).
//
// The logger fires per attempt — retries produce multiple records.
// nil is ignored. Default: do not log.
//
// In every record url is the route template, for example
// https://api.monobank.ua/personal/statement/{account}/{from}/{to},
// without the values in the path and without the query, and err names URLs
// the same way.
//
//	cli := personal.New(token, monobank.WithLogger(slog.Default()))
func WithLogger(l *slog.Logger) Option {
	return func(c *Client) {
		if l == nil {
			return
		}
		c.logger = l
	}
}

// WithRequestHook installs a callback invoked before every HTTP
// request (including each retry). The request has been resolved to
// its full URL and has the authorization headers set — the hook may
// add its own (for example, OpenTelemetry trace context,
// X-Correlation-Id). nil is ignored. The checks of the SDK come before it:
// what the hook puts into the request is not checked, such as text that is not
// UTF-8.
//
// Every attempt has a request of its own. What the hook changes in it, a header
// or a context with a time limit, is not in the next attempt, so a value that
// all of them share, such as the id of a call, belongs into the request or the
// context given to the call.
//
//	cli := personal.New(token, monobank.WithRequestHook(func(r *http.Request) {
//	    r.Header.Set("X-Correlation-Id", uuid.NewString())
//	}))
func WithRequestHook(fn func(*http.Request)) Option {
	return func(c *Client) {
		if fn == nil {
			return
		}
		c.onReq = fn
	}
}

// WithResponseHook installs a callback invoked after every HTTP
// response (success and failure). It runs IMMEDIATELY after
// http.Doer.Do, before parsing and before the expected-status check.
// It also runs with a nil response when the headers after the request
// hook cannot be sent.
// resp may be nil (if err != nil); err may be nil (when everything
// is fine). Useful for metrics (per-attempt latency, error counts).
// nil is ignored.
//
//	cli := personal.New(token, monobank.WithResponseHook(func(r *http.Response, err error) {
//	    if r != nil {
//	        metrics.Counter("mono.responses", "status", strconv.Itoa(r.StatusCode)).Inc()
//	    }
//	}))
//
// On a transport failure err wraps the error that [Client.Do] returns
// and has a method Request() *http.Request with the request of that
// attempt, so a hook that sees several requests at once can tell whose
// failure it is. Inspect err with errors.Is and errors.As, not with a
// type assertion:
//
//	var failed interface{ Request() *http.Request }
//	if errors.As(err, &failed) {
//	    log.Println("transport error:", failed.Request().Method, err)
//	}
func WithResponseHook(fn func(*http.Response, error)) Option {
	return func(c *Client) {
		if fn == nil {
			return
		}
		c.onResp = fn
	}
}

// WithBaseURL overrides the default base URL
// (https://api.monobank.ua). Handy for testing against httptest.Server,
// a recorded proxy, or alternative hosts (corp-api.monobank.ua is
// applied automatically inside [business.New], no need to set it
// here).
//
// SECURITY: if uri uses a non-https scheme AND the host is not a
// loopback, the client remembers [ErrInsecureBaseURL] and returns
// it from the very first [Client.Do]. Loopback covers the
// hostname "localhost" in any case plus any IP for which
// [net.IP.IsLoopback] is true (127.0.0.0/8 and ::1 — not just
// 127.0.0.1). This guards against accidentally deploying with a
// staging config that sends X-Token in cleartext. Opt out
// deliberately via [WithInsecureBaseURL].
//
// uri needs a scheme and a host. One without them, or with user info, a
// query, a fragment or a port outside 1..65535, is refused in the same way,
// with [ErrInvalidURL]. For a reverse proxy with Basic auth set the login with
// [WithRequestHook] and [http.Request.SetBasicAuth].
//
// The path of uri, if any, is put in front of every request path:
// WithBaseURL("https://proxy.example/mono") sends client-info to
// https://proxy.example/mono/personal/client-info. This is for a reverse
// proxy that routes by prefix and removes it before forwarding, so the
// [auth.Authorizer] sees, and the corporate signature covers, the path
// without the prefix: the path the bank receives. A trailing slash makes
// no difference. Request paths of the packages already start with the
// API's own segments (/personal, /ext, /api/merchant), so a base URL of
// one of the APIs is scheme and host only; a path such as the "/ext" of
// the Open Banking spec's server URLs would be doubled.
//
// Option order does NOT matter: [New] applies WithInsecureBaseURL
// first in a separate pass before evaluating the base-URL guard.
func WithBaseURL(uri string) Option {
	return func(c *Client) {
		if isInsecureBaseURL(uri) && !c.allowInsecureBaseURL {
			c.optErr = fmt.Errorf("%w: got %q", ErrInsecureBaseURL, redact.URL(uri))
			return
		}
		c.SetBaseURL(uri)
	}
}

// WithInsecureBaseURL deliberately allows an http:// URL on a
// non-loopback host in [WithBaseURL]. Useful for a recorded MITM
// proxy used for debugging (mitmproxy, burp) or staging setups
// behind a VPN where https is overkill. The default is false; turn
// it on only if you understand that the token will travel in
// cleartext and that is acceptable on your network.
//
// Option order is irrelevant — [New] resolves WithInsecureBaseURL
// in a dedicated pass before any other option runs.
func WithInsecureBaseURL(allow bool) Option {
	return func(c *Client) {
		c.allowInsecureBaseURL = allow
	}
}

// isInsecureBaseURL reports whether the scheme is not https and the
// host is not a loopback. Loopback means "localhost" in any case, or an
// IP for which [net.IP.IsLoopback] is true (127.0.0.0/8 and ::1) —
// not only "127.0.0.1" and "::1" exactly.
func isInsecureBaseURL(uri string) bool {
	u, err := url.Parse(uri)
	if err != nil || u == nil {
		return false
	}
	if u.Scheme == "https" || u.Scheme == "" {
		return false
	}
	host := u.Hostname()
	if strings.ToLower(host) == "localhost" { // EqualFold also takes letters outside ASCII
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

// WithRetry changes the automatic retry of transient failures (429, a 5xx but 501 and 505, and
// failures of the network), which is on without this option: 3 attempts in total, the first
// one included, with a base delay of 500 ms and a maximum of 30 s. The
// pause before a retry is what the response asks for in Retry-After, or
// else a random time between a half and the whole of
// baseDelay * 2^(retry-1), capped at maxDelay.
//
// WithRetry(1, 0, 0) turns retries off. Do that when something of your
// own already repeats requests, such as the client of [WithHTTPClient] or
// [WithHTTPDoer]: the attempts of the two layers multiply.
//
// attempts counts the first request too. 0 restores all three defaults,
// whatever the delays; a negative number turns retries off, as 1 does. A
// baseDelay or maxDelay that is not positive keeps the value set by an
// earlier WithRetry, else the default.
//
// Not every request is retried. GET, HEAD, PUT, DELETE and OPTIONS are;
// so are the read-only salary registry recipient search,
// personal.Client.PaymentStatus and corporate.Client.RegistrationStatus. Other POST
// and PATCH requests require an Idempotency-Key header or
// [WithUnsafeRetries]; and a method whose godoc says its request is sent
// once never is. A 4xx other than 429 is returned without a retry, because
// it is an answer and not an accident.
//
// After a failure of the network (a connection that breaks, before the
// answer or in the middle of it, a timeout of the attempt) it is not known
// whether the server got the request, so fewer are retried: GET, HEAD,
// OPTIONS, the read-only POST and requests with an Idempotency-Key. PUT,
// DELETE and what only [WithUnsafeRetries] allows are returned. Six methods
// of the SDK know what a 404 on a repeated DELETE means, so theirs is
// retried too if no answer began: DeleteContact, DeleteContactsBatch,
// DeletePayslips and DeleteImport of package business, RevokeConsent and
// CancelPayment of package openbanking. A request that could not connect at
// all (a failed lookup, a refused connection, a failed TLS handshake) was
// not sent, so it is retried whatever it is. A request that is sent once is
// retried only then: when no connection was made. This last rule holds only
// with the standard transport: the default client, or an *http.Client whose
// Transport is nil or an *http.Transport itself. Another one, a wrapper
// that adds tracing for example, or an [HTTPDoer] may not report its
// connections: with another transport a failed connection counts as an
// attempt that may have been carried out, so a call that is sent once, and
// any other write without a key, is not repeated after it. An
// *http.Transport with a function of yours in TLSNextProto counts as
// another one; so should one with RegisterProtocol for https, but the SDK
// cannot see that. Nothing is retried once the caller's context has ended.
//
// When the attempts are used up, the error is that of the last one. It may be a
// plain refusal although an earlier attempt was carried out and only its answer
// was lost: the text says so then, and [MayHaveBeenDone] is true.
//
// Each attempt has its own timeout, takes its own token from
// [WithRateLimiter] and runs the hooks again, so bound the whole call with
// a context deadline. Without one a call can take long while the bank keeps
// failing: with the defaults, a Retry-After of 30 s on every answer means 3
// requests and 60 s of pauses, and a limiter of one request a minute with a
// permanent 503 about 2 minutes, up to 3 if the token was just spent.
//
// A pause that would last until the context's deadline or longer is not
// slept: the call returns at once, with an error that wraps both
// [context.DeadlineExceeded] and the failure of the last attempt, an
// [APIError] for example. If the context ends, or the limiter fails, while
// the call waits to retry, the error wraps that error and the failure in the
// same way.
//
// maxDelay caps every backoff sleep. When the server asks for a wait in
// Retry-After (or corp-api's X-Rate-Limit-Retry-After-Seconds), that
// wait is slept if it is at most maxDelay; a longer one ends the
// retries and the error is returned at once, with the wait in
// [APIError.RetryAfter], since retrying sooner would only get the same
// answer. "Retry-After: 0" or a past date still waits 50 ms. No pause is
// longer than maxDelay, so with one below 50 ms every pause is that short.
// A date in Retry-After is measured from the Date of the same answer.
// Without a hint, the default 30 s cap cannot outlast Mono's 60-second
// limit on /personal/statement and /personal/client-info, and the
// personal spec documents no Retry-After header for those endpoints;
// pass maxDelay >= time.Minute, or avoid the 429 with
// [WithRateLimiter] / [WithStatementPacing].
func WithRetry(attempts int, baseDelay, maxDelay time.Duration) Option {
	return func(c *Client) {
		c.retry = c.retry.With(attempts, baseDelay, maxDelay)
	}
}

// WithUserAgentPrefix puts the application's own part in front of the
// User-Agent of every request, so that monobank support can tell its
// requests from those of other users of the SDK. By default the header is
// [UserAgent]; with "acme-receipts/2.1.0" it is
// "acme-receipts/2.1.0 go-monobank-sdk/vX.Y.Z (linux; go1.26.2)", and the
// SDK's part always stays. The jar and installment packages have the same
// option for their clients.
//
//	cli := personal.New(token, monobank.WithUserAgentPrefix("acme-receipts/2.1.0"))
//
// Give the application's name and version. The bank sees and may keep the
// value, so it must not hold a token, another secret or personal data.
//
// Spaces and tabs around the part are dropped. What is left has to be
// visible ASCII, spaces inside allowed. An empty part and one with any other
// character, a letter outside ASCII, a tab or a line break included, are
// refused: [New] returns no error, so every call of the client returns
// [ErrInvalidUserAgent], before anything is sent and without the value in
// the text. Parentheses make a comment in this header; that they are
// balanced is not checked and is yours to see to.
//
// A User-Agent that a request given to [Client.Do] already has wins. To
// replace the whole header use [WithUserAgent]; of the two options the last
// one counts.
func WithUserAgentPrefix(app string) Option {
	return func(c *Client) {
		ua, err := useragent.With(app)
		if err != nil {
			c.userAgentErr = fmt.Errorf("%w: %w", ErrInvalidUserAgent, err)

			return
		}
		c.userAgent, c.userAgentErr = ua, nil
	}
}

// WithUserAgent replaces the whole User-Agent the SDK sets on every
// request (default is [UserAgent]). To name your application prefer
// [WithUserAgentPrefix], which keeps the SDK's part: with WithUserAgent it
// stays only if the value has it.
//
// A value that is empty or only whitespace is ignored: the header stays as
// it was, by default [UserAgent]. A value with a line break or another ASCII
// control character but a tab, "\n" alone included, cannot be sent. [New]
// returns no error, so every call of the client returns
// [ErrInvalidUserAgent] instead, before anything is sent and without the
// value in the text, also for a request that has a User-Agent of its own.
// Any other value is sent as given, a tab and Ukrainian letters inside it
// too; over HTTP/1 net/http drops spaces and tabs around it. Of several
// WithUserAgent and [WithUserAgentPrefix] the last one that is not ignored
// counts.
//
// The bank sees and may keep the value, so it must not hold a token, another
// secret or personal data.
//
// It applies to the clients built on [Client]. The jar and installment
// packages have only WithUserAgentPrefix.
func WithUserAgent(ua string) Option {
	return func(c *Client) {
		switch {
		// Before the blank check, which would take "\n" for an empty value.
		case strings.ContainsFunc(ua, notInHeader):
			c.userAgentErr = fmt.Errorf("%w: it has a line break or an ASCII control character other than a tab",
				ErrInvalidUserAgent)
		case strings.TrimSpace(ua) != "":
			c.userAgent, c.userAgentErr = ua, nil
		}
	}
}

// notInHeader reports whether net/http refuses a header value with r in it.
func notInHeader(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }

// WithUnsafeRetries enables automatic retries for POST/PATCH without
// an Idempotency-Key header after a 5xx or a 429; [WithRetry] says which
// 5xx those are and what happens after a failure of the network. By default those are not retried,
// because a 502/504 from the load balancer can arrive AFTER upstream has already
// processed the request — a retry then does the operation twice.
//
// The option does not cover the SDK methods whose godoc says the request
// is sent once. Those are the calls that move money or create something
// that can be paid ([acquiring.Client.CreateInvoice],
// [acquiring.Client.CancelInvoice], [openbanking.Client.CreatePayment],
// [personal.Client.CreatePayment] and the like), the two that create and
// start an Open Banking consent ([openbanking.Client.CreateConsent]), the
// corporate calls that make a request ([corporate.Client.Auth],
// [corporate.Client.Register], [corporate.Client.SignatureCreate]), and the
// calls where a repeat could report work that was done as a failure, such as
// [acquiring.Client.RemoveInvoice]. A request you build yourself for
// [Client.Do] is not one of them, whatever its path.
//
// Of the APIs the SDK covers, only corp-api documents Idempotency-Key,
// on [business.Client.PreparePayment],
// [business.Client.CreateSalaryRegistry] and
// [business.Client.SubmitSalaryRegistryBatch], which set it (see
// [business.NewIdempotencyKey]). The header is not a general switch:
// on an endpoint that does not document it, acquiring included, the
// bank does not deduplicate, so a request built by hand for
// [Client.Do] with the header is retried without that protection. For
// the remaining POST methods (webhook addresses, contacts, payslips,
// keys), if you are sure the endpoint is
// idempotent on Mono's side or are happy to live with duplicates, set
// WithUnsafeRetries(true).
func WithUnsafeRetries(enabled bool) Option {
	return func(c *Client) {
		c.unsafeRetries = enabled
	}
}

// WithRateLimiter sets a client-side throttle. [RateLimiter.Wait]
// is called on EVERY attempt, including each retry — so a burst of
// retries after a 502/429 cannot blow past the limiter the moment
// the upstream recovers. nil is ignored. So with a limiter of one call per
// minute a retry waits a minute: with such an interval set WithRetry(1, 0, 0),
// or a deadline on the context. The key a webhook handler loads through the
// client is fetched outside the limiter.
//
// Mono has strict limits (for example, /personal/client-info is one
// call per 60 s); without a limiter the SDK relies solely on
// server-side 429 plus the backoff of [WithRetry]. A local limiter helps
// avoid getting 429-ed right away.
//
//	lim := monobank.NewLimiter(time.Minute, 1)
//	cli := personal.New(token, monobank.WithRateLimiter(lim))
//
// You can drop in any *golang.org/x/time/rate.Limiter — its Wait(ctx)
// signature matches [RateLimiter].
func WithRateLimiter(l RateLimiter) Option {
	return func(c *Client) {
		if l == nil {
			return
		}
		c.limiter = l
	}
}

// WithMaxResponseSize sets the largest response body, in bytes, that
// [Client.Do] accepts with an expected status. A longer one fails the
// call with an error wrapping [ErrResponseTooLarge], without reading the
// rest. The default is 64 MiB, far above any statement page or PDF the
// APIs return; a proxy or a captive portal in front of the API could
// otherwise answer with a page of any size and the whole of it would be
// kept in memory. n <= 0 keeps the default.
//
// The body of an unexpected status (an [*APIError]) is read up to 64
// KiB whatever this option says.
func WithMaxResponseSize(n int64) Option {
	return func(c *Client) {
		c.maxBody = n
	}
}

// DefaultStatementPacing is the pause the statement range helpers
// (for example personal.Client.TransactionsRange) keep between
// consecutive statement requests unless [WithStatementPacing] says
// otherwise. It follows the spec's limit for /personal/statement: "не
// частіше ніж 1 раз у 60 секунд".
const DefaultStatementPacing = time.Minute

// WithStatementPacing sets the minimum interval between the
// consecutive statement requests a single range call makes (window
// after window, and the re-fetches of a window that hit the row cap).
// The first request of a range call is never delayed; waiting honors
// the context. every <= 0 disables pacing — use that when a
// [RateLimiter] passed to [WithRateLimiter] already spaces statement
// calls, or in tests.
//
// Pacing is per range call: it does not coordinate separate calls or
// separate clients. monobank support (December 2026) said the
// 60-second statement limit counts per token, so concurrent range calls
// for different accounts may still hit 429.
//
//	cli := personal.New(token, monobank.WithStatementPacing(0)) // no pacing
func WithStatementPacing(every time.Duration) Option {
	return func(c *Client) {
		c.statementPacing = every
		c.statementPacingSet = true
	}
}

// publicAuth returns the default authorizer, behind a pointer as
// [Client] stores it.
func publicAuth() *auth.Authorizer {
	var a auth.Authorizer = auth.Public{}

	return &a
}

// New returns the base [Client] assembled from the supplied options.
// Without [WithAuth] the client uses [auth.Public] (no-op) — fine for
// the public bank endpoints via the bank sub-package, but not for
// personal, corporate, business or acquiring (which require real
// authorization; they normally call New themselves, adding their own
// [auth.Authorizer]). Transient failures of requests that are safe to
// repeat are retried by default; [WithRetry] says how and how to turn that
// off.
//
//	c := monobank.New(
//	    monobank.WithHTTPClient(myHTTP),
//	    monobank.WithRetry(5, 0, 0),
//	)
//
// Options are applied in two passes so [WithInsecureBaseURL] takes
// effect regardless of where it appears in the list. Each option
// runs twice — they are expected to be pure setters; if you wrote a
// custom Option with side effects, scope them to a single pass.
func New(opts ...Option) Client {
	base, _ := url.Parse(defaultBaseURL)
	c := Client{
		http:    &http.Client{Transport: transport.Default, CheckRedirect: noRedirect, Timeout: transport.Timeout},
		auth:    publicAuth(),
		baseURL: base,
		retry:   retry.Default,
	}
	// First pass: discover allowInsecureBaseURL on a throwaway probe
	// so the real apply can already see it when WithBaseURL fires.
	probe := c
	for _, opt := range opts {
		opt(&probe)
	}
	c.allowInsecureBaseURL = probe.allowInsecureBaseURL
	// Second pass: apply all options on the real client. optErr from
	// the probe is discarded; only the real pass counts.
	for _, opt := range opts {
		opt(&c)
	}

	return c
}
