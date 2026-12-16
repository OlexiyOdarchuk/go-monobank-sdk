package monobank

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// Client-level errors.
var (
	// ErrEmptyRequest indicates that [Client.Do] received a nil request.
	ErrEmptyRequest = errors.New("empty request")
	// ErrInvalidURL indicates that the client's baseURL is not valid
	// (usually never happens because [New] always sets a default; it
	// can occur after [Client.SetBaseURL] with an invalid string).
	ErrInvalidURL = errors.New("invalid URL")
	// ErrInsecureBaseURL indicates that [WithBaseURL] received a
	// non-https URL for a non-loopback host. This guards against
	// accidentally sending tokens in cleartext. For tests via httptest
	// or a custom localhost proxy, use a loopback host or opt in via
	// [WithInsecureBaseURL].
	ErrInsecureBaseURL = errors.New("base URL must be https for non-loopback hosts")
)

// Sentinel errors for the common HTTP statuses. [APIError.Is]
// implements errors.Is against them, giving convenient detection:
//
//	if errors.Is(err, monobank.ErrUnauthorized) { /* token expired */ }
//	if errors.Is(err, monobank.ErrTooManyRequests) { /* back off */ }
//
// On top of the sentinels, the full [APIError] is still reachable via
// errors.As (status code, ErrorDescription, raw body).
var (
	// ErrUnauthorized is HTTP 401: the token is invalid or expired.
	ErrUnauthorized = errors.New("monobank: unauthorized (401)")
	// ErrForbidden is HTTP 403: the token lacks rights for the endpoint.
	ErrForbidden = errors.New("monobank: forbidden (403)")
	// ErrNotFound is HTTP 404: endpoint or entity does not exist.
	ErrNotFound = errors.New("monobank: not found (404)")
	// ErrTooManyRequests is HTTP 429: rate limit exceeded.
	ErrTooManyRequests = errors.New("monobank: too many requests (429)")
)

// HTTPDoer is the minimal subset of *http.Client that [Client]
// depends on. Any transport that implements this interface (the
// standard client, a custom round-tripper, a test fake) plugs in via
// [WithHTTPDoer].
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// APIError is returned when a monobank HTTP response does not match
// any of the statuses the caller expected. It captures the method,
// full URL, received and expected status codes, plus the first 256
// characters of the body for diagnostics.
//
// [APIError.Error] shows the route template of the URL, for example
// /personal/statement/{account}/{from}/{to}, without the query: the
// string often ends up in logs. The URL field keeps the request URL as
// sent, path values and query included.
//
// If the response body is JSON of the shape {"errorDescription": "..."}
// (the Mono error format for the personal, corporate and business
// APIs — acquiring uses {"errCode", "errText"}, which the acquiring
// package parses itself), the [APIError.ErrorDescription] field holds the
// parsed message, and [APIError.ErrorCode] the errorCode field where
// the API sends one (corp-api does); otherwise both are empty and the
// original bytes remain in [APIError.Body].
type APIError struct {
	Method string
	// URL is the request URL as sent, with the values in its path and
	// query. Error() shows only its route template.
	URL                 string
	StatusCode          int
	ExpectedStatusCodes []int
	// ErrorDescription is the value of the errorDescription field from
	// the JSON body of the Mono response, when the body could be
	// parsed; otherwise empty.
	ErrorDescription string
	// ErrorCode is the machine-readable errorCode field from the same
	// JSON body, when present. Of the APIs on this error format only
	// corp-api (package business) documents it.
	ErrorCode string
	Body      []byte
}

func (e *APIError) Error() string {
	detail := e.ErrorDescription
	if detail == "" {
		detail = truncate(e.Body, 256)
	}
	return fmt.Sprintf("%s %s: HTTP %d (expected %v): %s",
		e.Method, templateURLString(e.URL), e.StatusCode, e.ExpectedStatusCodes, detail)
}

// Is enables errors.Is(apiErr, monobank.ErrUnauthorized) and similar
// checks for the common HTTP statuses. Other status codes map only
// to [APIError] itself — use errors.As for full access.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrUnauthorized:
		return e.StatusCode == http.StatusUnauthorized
	case ErrForbidden:
		return e.StatusCode == http.StatusForbidden
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case ErrTooManyRequests:
		return e.StatusCode == http.StatusTooManyRequests
	}
	return false
}

// errorBody is the JSON shape of the error that Mono returns from the
// personal, corporate and business APIs. Other sub-packages (acquiring
// with errCode/errText, installment with message) have their own
// formats and parse them themselves.
type errorBody struct {
	ErrorDescription string `json:"errorDescription"`
	ErrorCode        string `json:"errorCode"`
}

// parseErrorBody extracts errorDescription and errorCode from a JSON
// body. Both are "" if the body is not JSON or a field is missing.
func parseErrorBody(body []byte) errorBody {
	var e errorBody
	if len(body) == 0 {
		return e
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return errorBody{}
	}
	return e
}

func truncate(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n]) + "…"
}

// Client is the base HTTP transport for every monobank surface. Each
// sub-package (bank, personal, corporate, business, acquiring)
// composes [Client] with an [auth.Authorizer] from the auth package
// and the base URL tailored to its API. Routine code does not usually
// construct this type directly — use the sub-package factories
// ([personal.New], [bank.New] etc.).
type Client struct {
	http    HTTPDoer
	auth    auth.Authorizer
	baseURL *url.URL
	retry   retryPolicy
	limiter RateLimiter

	// statementPacing is set by [WithStatementPacing];
	// statementPacingSet distinguishes an explicit 0 (disabled) from
	// "not configured" (DefaultStatementPacing).
	statementPacing    time.Duration
	statementPacingSet bool
	userAgent          string

	// unsafeRetries allows retrying POST/PATCH without an
	// Idempotency-Key. Default is false: methods that are not provably
	// idempotent are retried only when the Idempotency-Key header is
	// set (otherwise a retry loop after 502/504 can create a duplicate
	// operation).
	unsafeRetries bool

	// allowInsecureBaseURL is the bypass for [WithInsecureBaseURL]. By
	// default, an http:// URL pointing at a non-loopback host is
	// rejected with [ErrInsecureBaseURL] on the first Do.
	allowInsecureBaseURL bool

	// optErr holds the error produced while applying an Option (for
	// example, insecure base URL or a parse failure in SetBaseURL).
	// It is STICKY — every subsequent [Client.Do] returns the same
	// error. Construction-time misconfiguration is treated as fatal
	// for the lifetime of the client. If a test needs to recover
	// from a deliberately-broken option, build a fresh client via
	// [New] rather than mutating in place.
	optErr error

	logger *slog.Logger
	onReq  func(*http.Request)
	onResp func(*http.Response, error)
}

// ChainRequestHook composes fn on top of the client's existing
// request hook so the previous hook still fires (first), then fn.
// If no hook was installed before, fn becomes the sole hook.
//
// Used by integrations that want to add their own request-side
// behavior (OpenTelemetry span start, custom headers) without
// stomping on a hook the application installed via
// [WithRequestHook]. nil is ignored.
func (c *Client) ChainRequestHook(fn func(*http.Request)) {
	if fn == nil {
		return
	}
	prev := c.onReq
	if prev == nil {
		c.onReq = fn
		return
	}
	c.onReq = func(r *http.Request) {
		prev(r)
		fn(r)
	}
}

// ChainResponseHook composes fn on top of the client's existing
// response hook. Existing hook runs first, then fn. nil is ignored.
func (c *Client) ChainResponseHook(fn func(*http.Response, error)) {
	if fn == nil {
		return
	}
	prev := c.onResp
	if prev == nil {
		c.onResp = fn
		return
	}
	c.onResp = func(resp *http.Response, err error) {
		prev(resp, err)
		fn(resp, err)
	}
}

// SetBaseURL overrides the base URL of an already-constructed client.
// On a parse failure it records the error in c.optErr (which surfaces
// from the very first [Client.Do]) and leaves the previous value in
// place. For routine code use [WithBaseURL] when constructing
// through [New]; this method exists for sub-packages that assemble
// [Client] incrementally.
//
// Previously SetBaseURL silently kept the old value — a fat-finger
// in the URL would mean every request went to the default
// production host, which is the worst kind of "works on my
// machine" bug for staging configs.
func (c *Client) SetBaseURL(uri string) {
	u, err := url.Parse(uri)
	if err != nil || u == nil {
		// Preserve the first option error; subsequent failures are
		// silenced so a later good SetBaseURL can recover state.
		if c.optErr == nil {
			c.optErr = fmt.Errorf("%w: %v", ErrInvalidURL, err)
		}
		return
	}
	c.baseURL = u
}

// Close stops the background resources attached to the client
// (currently the sweeper goroutine of [KeyedLimiter], when such a
// limiter was passed via [WithRateLimiter]). Safe to call on a client
// that does not need Close (returns nil).
//
// Implements [io.Closer], so the standard defer pattern just works:
//
//	cli := personal.New(token, monobank.WithRateLimiter(klim))
//	defer cli.Close()
//
// Without Close, the sweeper goroutine of [KeyedLimiter] stays alive
// until the process exits (a leak in tests, but normal in long-running
// services with a single global client).
//
// Pointer receiver for consistency with [Client.SetBaseURL] /
// ChainRequestHook / ChainResponseHook. Existing callers using a
// value receiver via sub-package wrappers still work — Go addresses
// values automatically when needed.
func (c *Client) Close() error {
	if closer, ok := c.limiter.(interface{ Stop() }); ok {
		closer.Stop()
	}
	return nil
}

// StatementPacing returns the interval configured by
// [WithStatementPacing], or [DefaultStatementPacing] when the option
// was not used. A value <= 0 means pacing is disabled. Sub-packages
// call it from their statement range helpers.
func (c Client) StatementPacing() time.Duration {
	if !c.statementPacingSet {
		return DefaultStatementPacing
	}

	return c.statementPacing
}

// Do executes req against c.baseURL and decodes the response into v.
// The number of expected status codes is arbitrary; the default is
// http.StatusOK. If the response has a different code, returns
// [*APIError].
//
// The type of v selects the decoding mode:
//   - nil — the body is simply read and discarded;
//   - *[]byte — the raw body bytes are written into v;
//   - io.Writer — the body is copied to the Writer;
//   - otherwise — decoded as JSON into v.
//
// Transient failures (5xx, 429) are retried per [WithRetry]
// (honoring Retry-After). Context cancellation exits immediately.
//
// The method is exported so sub-packages (bank, personal, corporate,
// business, acquiring) share one HTTP plumbing (retry, base-URL
// resolution, error mapping) instead of reimplementing it. Pass an
// *http.Request with a path-only URL — it is resolved against the
// configured base URL.
func (c Client) Do(req *http.Request, v any, expectedStatusCodes ...int) error {
	if c.optErr != nil {
		return c.optErr
	}
	if req == nil {
		return ErrEmptyRequest
	}
	if c.baseURL == nil {
		return ErrInvalidURL
	}
	if len(expectedStatusCodes) == 0 {
		expectedStatusCodes = []int{http.StatusOK}
	}

	target, err := url.Parse(req.URL.String())
	if err != nil {
		return fmt.Errorf("parse request URL: %w", err)
	}
	// Reject an absolute URL in req.URL — otherwise [url.URL.ResolveReference]
	// would silently let the caller bypass c.baseURL and send the
	// request to any host. Sub-packages always construct path-only
	// requests (NewRequestWithContext + "/personal/..."), so this guard
	// catches a misuse not a normal flow.
	if target.IsAbs() {
		return fmt.Errorf("%w: req.URL must be path-only, got %q", ErrInvalidURL, templateURL(target))
	}
	req.URL = c.baseURL.ResolveReference(target)
	if req.Header.Get("Content-Type") == "" && req.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Header.Get("User-Agent") == "" {
		ua := c.userAgent
		if ua == "" {
			ua = UserAgent()
		}
		req.Header.Set("User-Agent", ua)
	}

	if c.auth != nil {
		if err := c.auth.SetAuth(req); err != nil {
			return fmt.Errorf("SetAuth: %w", err)
		}
	}

	// Read the body once and set GetBody so retries can re-read it.
	// http.NewRequest sets GetBody itself for
	// *bytes.Reader/*bytes.Buffer/*strings.Reader; here we cover the
	// case of an arbitrary io.Reader.
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		buf, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return fmt.Errorf("read request body: %w", err)
		}
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(buf)), nil
		}
		req.Body = io.NopCloser(bytes.NewReader(buf))
		if req.ContentLength == 0 {
			req.ContentLength = int64(len(buf))
		}
	}

	// limiter.Wait is called inside attemptFn so retries also consume
	// a token. Without that, a burst of retries after a 502/429 would
	// blow past the limiter the moment the upstream comes back —
	// exactly the situation a client-side throttle should smooth out.
	attemptFn := func() error {
		if c.limiter != nil {
			if err := c.limiter.Wait(req.Context()); err != nil {
				return err
			}
		}
		return c.attempt(req, v, expectedStatusCodes)
	}
	if !c.shouldRetry(req) {
		return attemptFn()
	}
	return c.retry.run(req.Context(), attemptFn)
}

// shouldRetry reports whether req may be automatically retried on a
// transient failure. GET/HEAD/PUT/DELETE/OPTIONS are always retried
// (idempotent per HTTP semantics). POST/PATCH only when the caller
// explicitly set Idempotency-Key (the bank deduplicates) or via
// [WithUnsafeRetries].
func (c Client) shouldRetry(req *http.Request) bool {
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions:
		return true
	case http.MethodPost, http.MethodPatch:
		return c.unsafeRetries || req.Header.Get("Idempotency-Key") != ""
	default:
		return false
	}
}

func (c Client) attempt(req *http.Request, v any, expectedStatusCodes []int) error {
	// Reset the body before each attempt — http.Transport fully
	// consumes Body during the previous Do.
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return fmt.Errorf("get request body: %w", err)
		}
		req.Body = body
	}

	if c.onReq != nil {
		c.onReq(req)
	}
	if c.logger != nil {
		c.logger.Debug("monobank: sending request",
			slog.String("method", req.Method),
			slog.String("url", withoutQuery(req.URL)))
	}

	start := time.Now()
	resp, rawErr := c.http.Do(req)
	dur := time.Since(start)
	err := templateURLError(rawErr)

	if c.onResp != nil {
		c.onResp(resp, err)
	}
	if c.logger != nil {
		if err != nil {
			c.logger.Warn("monobank: http error",
				slog.String("method", req.Method),
				slog.String("url", templateURL(req.URL)),
				slog.Duration("duration", dur),
				slog.Any("err", redactLogError(rawErr, req.URL)))
		} else {
			c.logger.Debug("monobank: http response",
				slog.String("method", req.Method),
				slog.String("url", withoutQuery(req.URL)),
				slog.Int("status", resp.StatusCode),
				slog.Duration("duration", dur))
		}
	}

	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if !slices.Contains(expectedStatusCodes, resp.StatusCode) {
		body, _ := io.ReadAll(resp.Body)
		parsed := parseErrorBody(body)
		apiErr := &APIError{
			Method:              req.Method,
			URL:                 req.URL.String(),
			StatusCode:          resp.StatusCode,
			ExpectedStatusCodes: expectedStatusCodes,
			ErrorDescription:    parsed.ErrorDescription,
			ErrorCode:           parsed.ErrorCode,
			Body:                body,
		}
		if isTransientStatus(resp.StatusCode) {
			return &transientStatus{
				code:       resp.StatusCode,
				retryAfter: parseRetryAfter(resp.Header),
				cause:      apiErr,
			}
		}
		return apiErr
	}

	// Empty body (204 No Content or Content-Length: 0) — do not try to
	// JSON-decode, because json.Decoder.Decode on an empty stream
	// returns io.EOF. For DELETE methods this is a valid success
	// response.
	if resp.StatusCode == http.StatusNoContent || resp.ContentLength == 0 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	switch out := v.(type) {
	case nil:
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	case *[]byte:
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("read response body: %w", err)
		}
		*out = body
		return nil
	case io.Writer:
		if _, err := io.Copy(out, resp.Body); err != nil {
			return fmt.Errorf("copy response body: %w", err)
		}
		return nil
	default:
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		// json.Decoder.Decode stops at the end of the first JSON
		// value but may leave trailing bytes (whitespace, an extra
		// newline, a sneaky proxy footer). Drain them so net/http
		// can return the underlying TCP connection to the pool
		// instead of closing it — measurable win on hot endpoints.
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
}

// isTransientStatus reports whether an HTTP status code is worth retrying.
func isTransientStatus(code int) bool {
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}
