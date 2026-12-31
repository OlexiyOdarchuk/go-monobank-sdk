package monobank

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/acquiringopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/answerheader"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/basecheck"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/baseurl"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errmessage"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keyfetch"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/limitkey"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lostanswer"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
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
	// ErrEmptyResponse indicates that a response with an expected status
	// had no body, or null, where [Client.Do] was asked to decode JSON. A
	// Content-Length: 0 body and an empty chunked one both give it. The
	// calls of package business that return the id of what they made, or
	// the state of a payment or a salary registry, wrap it for a body
	// without that field too. So do the calls of personal, corporate and
	// bank that say so in their godoc, for a body without the field or the
	// list they read. Package acquiring wraps it for a body without a field
	// that the call needs, and for an errCode with an expected status.
	ErrEmptyResponse = errors.New("monobank: empty response body")
	// ErrResponseTooLarge indicates that a response body with an
	// expected status was longer than the limit set by
	// [WithMaxResponseSize].
	ErrResponseTooLarge = errors.New("monobank: response body too large")
	// ErrInvalidUserAgent is returned by every call of a client whose
	// [WithUserAgentPrefix] was given a part that is empty or only spaces
	// and tabs, or has a character other than a space and visible ASCII, or whose
	// [WithUserAgent] was given a value that a header cannot carry: one with
	// a line break or an ASCII control character other than a tab. Nothing
	// is sent, and the error text does not repeat the value.
	ErrInvalidUserAgent = errors.New("monobank: invalid User-Agent")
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
	// ErrTooManyRequests is HTTP 429: rate limit exceeded. Only the
	// status decides: the specs give the code TMR only under 429, and an
	// [APIError] with ErrorCode TMR and another status does not match.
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
// any of the statuses the caller expected.
//
// [APIError.Error] shows the status, the method, the route template of the
// URL, for example /personal/statement/{account}/{from}/{to}, and the code
// and the description of the bank, as "code: description". It does not show
// the values in the path, the query or the body, because the string often
// ends up in logs. fmt with every verb and slog print the same text, and
// encoding/json writes the same data. The fields hold everything as it was
// sent.
//
// A type that embeds *APIError gets its Format, LogValue and MarshalJSON too,
// so it prints as the APIError alone: give it methods of its own, or keep the
// error in a named field and return it from Unwrap.
//
// What the bank sent is printed so that the text stays on one line and
// readable in logs: control characters, the line and paragraph separators
// U+2028 and U+2029 and characters that are not drawn (zero-width ones,
// bidirectional controls) are written as \n, \r, \t or \u{202e}, a
// backslash as \\, and bytes that are not UTF-8 as U+FFFD; other text,
// Ukrainian included, is printed as it is. A code and a description are cut
// to their first 512 characters, with an ellipsis. The escapes are those of
// monobank-rs. The fields are not escaped.
//
// [APIError.ErrorDescription] is the first of errorDescription (personal,
// corporate and business APIs), errText (acquiring, a webhook relay) and
// message that the body has as a text. Package openbanking fills it and
// ErrorCode from the first message of the body. The original bytes remain
// in [APIError.Body].
type APIError struct {
	Method string
	// URL is the request URL as sent, with the values in its path and
	// query. Error() shows only its route template.
	URL                 string
	StatusCode          int
	ExpectedStatusCodes []int
	// ErrorDescription is what the bank says about the error, when the body
	// could be parsed; otherwise empty. A number in errorDescription is kept
	// as the text it was written with.
	ErrorDescription string
	// ErrorCode is the machine-readable code from the same JSON body:
	// the errorCode field, or errCode when errorCode is absent, blank or
	// gives no code. Of the APIs that answer with errorDescription only
	// corp-api (package business) documents a code, errorCode, and its
	// examples show strings; acquiring and a relay (package
	// webhook/relay) send errCode. In either field a number is kept as
	// the text it was written with, and a blank string or a value of any
	// other type gives no code. Neither affects ErrorDescription.
	//
	// A code longer than 512 characters (not bytes) is cut to its first
	// 512, as in monobank-rs; its form is not checked, so it may hold
	// control characters.
	//
	// Differences from monobank-rs: the names of the fields match in any
	// letter case (ERRCODE too), as encoding/json does, where monobank-rs
	// reads only the exact names; a number keeps its spelling (1e3),
	// where monobank-rs normalizes it; and TMR, the code for too many
	// requests, is [ErrTooManyRequests] only at status 429, where
	// monobank-rs reads it as a rate limit at any status.
	ErrorCode string
	// Body is the response body, at most its first 64 KiB: a proxy or
	// a captive portal in front of the API can answer with a page of
	// any size.
	Body []byte
	// RetryAfter is the wait the server asked for, in Retry-After or in
	// corp-api's X-Rate-Limit-Retry-After-Seconds, or 0 if it gave none
	// (or asked for none). A wait longer than the maxDelay of
	// [WithRetry] (30 s by default) is not slept: the error is returned
	// at once, and the caller decides whether to come back after
	// RetryAfter. A longer wait than 24 hours is given as 24 hours. A date in
	// Retry-After is measured from the Date of the same answer, or from the
	// local clock if there is none.
	RetryAfter time.Duration

	// TraceID is the Trace-Id header of the response, or empty: quote it to
	// the support of the bank. Error() does not show it.
	TraceID string

	// page says that the response was HTML by its Content-Type.
	page bool
}

// maxErrorBodySize bounds the body read for an [APIError]. monobank's
// error bodies are a few hundred bytes; the rest of a longer one is not
// read.
const maxErrorBodySize = 64 << 10

// maxErrorCodeCharacters bounds [APIError.ErrorCode]; acquiring and jar
// have the same limit.
const maxErrorCodeCharacters = banktext.MaxCodeCharacters

func (e *APIError) Error() string {
	code, detail := banktext.Line(e.ErrorCode), banktext.Line(e.ErrorDescription)
	switch {
	case code == "" && detail == "":
		detail = "no readable message"
		if said := lenient.ReadFailure(jsonfield.WithoutMark(e.Body)).String(); said != "" {
			detail = "the answer has " + said
		}
	case detail == "":
		detail = code
	case code != "":
		detail = code + ": " + detail
	}

	return fmt.Sprintf("%s %s: HTTP %d (expected %v): %s",
		e.Method, templateURLString(e.URL), e.StatusCode, e.ExpectedStatusCodes, detail)
}

// LogValue implements [slog.LogValuer] with the text of Error.
func (e APIError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// Format prints the text of Error for every verb, %#v included.
func (e APIError) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// MarshalJSON writes the fields under their Go names, without the body, the
// trace id and the values in the URL.
func (e APIError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Method              string
		URL                 string
		StatusCode          int
		ExpectedStatusCodes []int
		ErrorDescription    string
		ErrorCode           string
		RetryAfter          time.Duration
	}{
		e.Method, templateURLString(e.URL), e.StatusCode, e.ExpectedStatusCodes,
		banktext.Short(e.ErrorDescription), banktext.Short(e.ErrorCode), e.RetryAfter,
	})
}

// IsEdgeBlock reports whether e is a 403 with a page instead of an answer of
// the API: its Content-Type is text/html, or its body is neither blank nor
// JSON. It can mean that the bank's edge has blocked the address after too
// many requests, typically for about a day; stop calling from it. A 403 with
// JSON or without a body is the bank refusing the request, see
// [ErrForbidden]. The bank does not document this; the rule is that of
// monobank-rs.
func (e *APIError) IsEdgeBlock() bool {
	body := bytes.TrimSpace(jsonfield.WithoutMark(e.Body))

	return e.StatusCode == http.StatusForbidden && (e.page || (len(body) > 0 && !json.Valid(body)))
}

// IsVPNBlocked reports whether e is a 400 with VPN_BLOCKED, which developers
// got when the bank took their address for a VPN, a proxy or a hosting
// provider. The bank does not document it, nor which field carries it, so
// the code and the description are both looked at. Try another network.
func (e *APIError) IsVPNBlocked() bool {
	const blocked = "VPN_BLOCKED"

	return e.StatusCode == http.StatusBadRequest && (e.ErrorCode == blocked || e.ErrorDescription == blocked)
}

// isHTML reports whether h has the type text/html, with any parameters.
func isHTML(h http.Header) bool {
	media, _, _ := strings.Cut(h.Get("Content-Type"), ";")

	return strings.EqualFold(strings.TrimSpace(media), "text/html")
}

// text is a JSON string; a value of another type leaves it empty and does
// not make the rest of the body unreadable.
type text string

// UnmarshalJSON never fails.
func (t *text) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		*t = text(s)
	}

	return nil
}

// filled returns the text, "" if it is blank.
func (t text) filled() string {
	if strings.TrimSpace(string(t)) == "" {
		return ""
	}

	return string(t)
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

// errorBody is the part of an error body that [APIError] keeps: the
// errorDescription and errorCode of the personal, corporate and business APIs,
// the errCode and errText of acquiring and of a relay, and message. Package
// installment has its own client and parses its errors itself.
type errorBody struct {
	ErrorDescription string
	ErrorCode        string
}

// parseErrorBody extracts the description, the first of errorDescription,
// errText and message, and the code, errorCode or
// else errCode, from a JSON body, and cuts the code to
// [maxErrorCodeCharacters]. Both are "" if the body is not a complete
// JSON object or a field is missing or blank. A field of an unexpected type is ""
// and does not affect the others: the codes and errorDescription are read by
// [lenient.Failure], and for the others encoding/json decodes the rest of the object after a
// type mismatch, so that error is not a reason to drop the result.
func parseErrorBody(body []byte) errorBody {
	if len(body) == 0 {
		return errorBody{}
	}
	var wire struct {
		ErrText text `json:"errText"`
		Message text `json:"message"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		// A body that is not valid JSON is rejected before anything is
		// decoded. Only a type mismatch leaves a partial result worth
		// keeping.
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			return errorBody{}
		}
	}

	said := lenient.ReadFailure(body)

	return errorBody{
		ErrorDescription: cmp.Or(said.ErrorDescription.Text, wire.ErrText.filled(), wire.Message.filled()),
		ErrorCode:        banktext.First(said.Code(), maxErrorCodeCharacters),
	}
}

// Client is the base HTTP transport for every monobank surface. Each
// sub-package (bank, personal, corporate, business, acquiring)
// composes [Client] with an [auth.Authorizer] from the auth package
// and the base URL tailored to its API. Routine code does not usually
// construct this type directly — use the sub-package factories
// ([personal.New], [bank.New] etc.).
type Client struct {
	http HTTPDoer
	// auth points to the interface rather than holding it: fmt does
	// not call methods on unexported fields, and it prints a pointer
	// to an interface as an address for every verb, so a client that
	// is printed does not show the token or key the authorizer holds.
	auth    *auth.Authorizer
	baseURL *url.URL
	// baseURLSet says that the application chose baseURL, for the reports of
	// undocumented behaviour.
	baseURLSet bool
	retry      retry.Policy
	limiter    RateLimiter

	// statementPacing is set by [WithStatementPacing];
	// statementPacingSet distinguishes an explicit 0 (disabled) from
	// "not configured" (DefaultStatementPacing).
	statementPacing    time.Duration
	statementPacingSet bool
	userAgent          string
	// userAgentErr is set while the last value given to
	// [WithUserAgentPrefix] or [WithUserAgent] cannot be sent; every
	// [Client.Do] returns it. It is apart from optErr so that a later
	// option can replace the value.
	userAgentErr error

	// unsafeRetries allows retrying POST/PATCH without an
	// Idempotency-Key. Default is false: methods that are not provably
	// idempotent are retried only when the Idempotency-Key header is
	// set (otherwise a retry loop after 502/504 can create a duplicate
	// operation).
	unsafeRetries bool

	// maxBody is set by [WithMaxResponseSize]; 0 means
	// defaultMaxResponseSize.
	maxBody int64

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

	// undocumented is what the package of an API knows of its answers, for the
	// reports of undocumented behaviour; nil for a client made with [New],
	// which reports nothing. Package undocopt sets it.
	undocumented func() *undocopt.Package

	// acquiring is what the options of package acquiring set. Only that
	// package reads it, through package acquiringopt.
	acquiring acquiringopt.Settings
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
// If uri is not a base URL (see [WithBaseURL]) it records the error in c.optErr (which surfaces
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
	problem := baseurl.Problem(uri)
	if err != nil || problem != "" {
		// The first option error stays, whatever is set later: a good
		// SetBaseURL does not clear it.
		if c.optErr == nil {
			c.optErr = fmt.Errorf("%w: base URL: %s", ErrInvalidURL, problem)
		}
		return
	}
	c.baseURL, c.baseURLSet = u, true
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
// A limiter may serve several clients. Close of any of them stops its sweeper
// for all: the limiter keeps the pace, and no longer drops the buckets of keys
// not in use.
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
//   - nil — the body is discarded;
//   - *[]byte — the raw body bytes are written into v;
//   - io.Writer — the body is copied to the Writer;
//   - otherwise — decoded as JSON into v. An empty body is then an
//     error wrapping [ErrEmptyResponse], except for 204 No Content and
//     HEAD, which have no body by definition. Endpoints that document
//     no body pass nil. null is an error wrapping [ErrEmptyResponse] too,
//     except into a *[json.RawMessage], which gets it as it is. Data after
//     the value is an error. One byte order mark before it is skipped, also
//     in the body of an error; the other modes keep it.
//
// A JSON object with a 2xx in which errCode, errorCode or errorDescription says
// something is an [*APIError], unless v can show that field: a struct with a
// field for its JSON name, a map, an interface, a type with an UnmarshalJSON of
// its own, a *[]byte or a Writer. null, a blank string, false, and a list or an
// object of nothing but these say nothing; a number does, 0 too. If v can show
// the field, and for an expected status that is not a 2xx, it is an error only
// with nothing else beside it: the three fields, an errText, a trace id and
// keys with no value but empty ones at any depth do not count. With v == nil it
// is an error also if the answer to a read breaks off after it came whole. The
// methods of the sub-packages take any of the three for an error, except an
// errCode where it is data, as in acquiring's invoice. A Writer is
// checked if it has Bytes() []byte, and what the call wrote is then taken
// back with Len() int and Truncate(int); [bytes.Buffer] has all three.
//
// Accept is application/json unless req has one of its own.
//
// A body with an expected status that is longer than the limit of
// [WithMaxResponseSize] is an error wrapping [ErrResponseTooLarge]; in
// io.Writer mode the Writer has by then received the bytes up to the
// limit.
//
// If such a body breaks off, the call is retried as after any failure of
// the network, see [WithRetry]. A Writer gets the body of the last attempt
// only if it has Len() int and Truncate(int), as [bytes.Buffer] does; one
// without them that has already received a part gets the error instead. A
// type that embeds a bytes.Buffer is truncated as well, but state of its
// own is not reset. A request that changes something (not GET, HEAD,
// OPTIONS or a read-only POST) succeeds if the part that came is a whole
// JSON object, list or string, except into a Writer.
//
// The error of a request that changes something says once that the operation
// may have been done, unless the bank refused it or [NotSent] is true: after
// a lost answer, a time-out, a 408, a 5xx, a success status that was not
// expected or an answer that cannot be used. A 4xx, 429 included, is a refusal
// and says it only if an earlier attempt of the call ended in one of these
// ways; so does a failure to connect. For an unusable answer into a Writer the
// caller has to say it. The error then wraps the [*APIError] or the
// [*net/url.Error]: use [errors.As], not a type assertion. [os.IsTimeout] and
// err.(net.Error) are false for it: use [errors.As] with a [net.Error] or
// errors.Is(err, context.DeadlineExceeded). [MayHaveBeenDone] is true for every
// such error, that of an answer into a Writer included.
//
// Transient failures (429, and 5xx but 501 and 505) are retried by default, up to 3 attempts
// in total (honoring Retry-After; [WithRetry] changes the numbers or
// turns retries off, and says what is retried after a failure of the
// network): GET, HEAD, PUT, DELETE and OPTIONS requests,
// the read-only POST of the salary registry recipient search, of
// personal.Client.PaymentStatus and of
// corporate.Client.RegistrationStatus, and other POST and
// PATCH as [WithUnsafeRetries] describes. An SDK method whose endpoint
// is not safe to repeat sends its request once and says so in its
// godoc. Context cancellation exits immediately.
//
// Below this loop net/http's transport may repeat a request by itself. A write
// is repeated only by the SDK's own retries, and every attempt is counted: it
// reaches the transport with a nil GetBody or with an
// [net/http/httptrace.ClientTrace] in its context, and a stopped repeat is an
// error that is not [context.Canceled].
//
// Do works on a copy of req for each attempt and leaves req as it is, but for
// its body, which it closes. An attempt starts from the headers and the context
// of the call, with the headers of the [auth.Authorizer]; what a request hook
// changed is for its attempt alone. If a next attempt cannot be prepared, the
// error wraps the reason and the failure of the attempt before.
//
// The method is exported so sub-packages (bank, personal, corporate,
// business, acquiring) share one HTTP plumbing (retry, base-URL
// resolution, error mapping) instead of reimplementing it. Pass an
// *http.Request with a path-only URL: it is appended to the path of the
// configured base URL (see [WithBaseURL]).
//
// Invalid header and trailer names or values already present on the
// request are refused before the transport. The error for a value names
// its header or trailer, the error for a name does not quote it, and
// neither carries the value. An invalid User-Agent value matches
// [ErrInvalidUserAgent]. Headers added during authorization or by a
// request hook are checked on every attempt too.
func (c Client) Do(req *http.Request, v any, expectedStatusCodes ...int) error {
	if req == nil {
		p := progress{}

		return p.call.End(c.do(&p, req, v, expectedStatusCodes))
	}
	p := progress{ctx: req.Context(), stage: "the client refused the request"}
	err := p.call.End(c.do(&p, req, v, expectedStatusCodes))
	if err != nil {
		// Counts only if no attempt reached the transport, see attempt.
		notsent.Report(p.ctx, err, p.stage)
	}

	return err
}

// progress is what [Client.Do] keeps for one call beside its request: what it
// has to say to the tracker of package notsent, if its caller set one, and
// what it took out of the request's context.
type progress struct {
	// ctx is the caller's: a request hook or an authorizer may replace the
	// request's.
	ctx context.Context
	// stage is why the call failed if it did so before the transport.
	stage string
	// call is what [NotSent] and [MayHaveBeenDone] will say of the error.
	call notsent.Call
	// errorMessage reads the message of an error body, if the API has its own
	// way to spell it.
	errorMessage errmessage.Reader
	// header gets the headers of an answer with an expected status, if the
	// call asked for them.
	header  *http.Header
	errcode errcode.Mark
	// undo takes back what an attempt wrote to the caller's writer.
	undo func()
	// pending says that the last attempt may have been carried out, earlier that
	// one before it may.
	pending, earlier bool
	// told says that the caller words the last error itself.
	told bool
	// attempt counts the attempts from 1.
	attempt int
	// seen is the answer of the last attempt, for the reports of undocumented
	// behaviour, and report what there may be to report of it; nil when the
	// client makes none.
	seen   *undocopt.Answer
	report func()
}

func (c *Client) do(p *progress, req *http.Request, v any, expectedStatusCodes []int) error {
	if req != nil && req.Body != nil {
		// Whatever ends the call, and after its last attempt: GetBody may reopen
		// this very body.
		defer req.Body.Close()
	}
	if c.optErr != nil {
		return c.optErr
	}
	if c.userAgentErr != nil {
		return c.userAgentErr
	}
	if req == nil {
		return ErrEmptyRequest
	}
	if c.baseURL == nil {
		return ErrInvalidURL
	}
	if req.URL == nil {
		return fmt.Errorf("%w: the request has none", ErrInvalidURL)
	}
	if check := basecheck.From(req.Context()); check != nil {
		if err := check(c.baseURL); err != nil {
			return err
		}
	}
	if err := checkRequestHeaders(req); err != nil {
		return err
	}
	if err := c.checkToken(req); err != nil {
		return err
	}
	if len(expectedStatusCodes) == 0 {
		expectedStatusCodes = []int{http.StatusOK}
	}

	target, err := url.Parse(req.URL.String())
	if err != nil {
		return fmt.Errorf("parse request URL: %w", err)
	}
	// A target is a path on the base URL; one with a scheme or a host of its
	// own is refused.
	if target.IsAbs() || target.Host != "" || target.User != nil {
		return fmt.Errorf("%w: req.URL must be path-only, got %q", ErrInvalidURL, templateURL(target))
	}
	// Resolve against scheme and host only: the base URL's path is a
	// prefix, added after authorization (see addPathPrefix).
	host := *c.baseURL
	host.Path, host.RawPath = "", ""
	// call is what every attempt starts from, with a copy of it. Its headers may
	// be the map of req, so they are replaced and never changed.
	call := *req
	call.URL = host.ResolveReference(target)

	// Read the body once and set GetBody so retries can re-read it.
	// http.NewRequest sets GetBody itself for
	// *bytes.Reader/*bytes.Buffer/*strings.Reader; here we cover the
	// case of an arbitrary io.Reader.
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		buf, err := io.ReadAll(req.Body)
		if err != nil {
			return fmt.Errorf("read request body: %w", err)
		}
		call.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(buf)), nil
		}
		if req.ContentLength == 0 {
			call.ContentLength = int64(len(buf))
		}
	}

	// What a sub-package put into the context is for this call alone. A hook
	// can reuse the request context for a different endpoint, so none of it
	// stays there. Explicit caller keys still follow it.
	//
	// The rules of the repeats are asked now too: a key that a hook sets may be
	// a new one for each attempt, which protects from nothing.
	r := rules{marked: noretry.Is(req.Context()), read: readpost.Is(req), retry: c.shouldRetry(req)}
	r.again = r.retry && repeatable(req)
	r.ownWords = lostanswer.MayRepeat(req)
	r.repeat = r.again || r.retry && r.ownWords
	r.keyed = req.Header.Get("Idempotency-Key") != ""
	routeKey := limitkey.From(req.Context())
	p.errorMessage = errmessage.From(req.Context())
	p.header = answerheader.From(req.Context())
	p.errcode = errcode.Of(req.Context())
	watched := undocopt.From(req.Context())
	if p.seen = watched; watched == nil && c.undocumented != nil {
		p.seen = new(undocopt.Answer)
	}
	// A handler's key fetch neither waits for a slot nor takes one of the
	// caller's: the bank waits only seconds for the handler's answer.
	limiter := c.limiter
	if keyfetch.Is(req) {
		limiter = nil
	}
	ctx := req.Context()
	if routeKey != "" || p.errorMessage != nil || p.header != nil || errcode.IsMarked(req.Context()) || watched != nil || r.marked ||
		basecheck.From(req.Context()) != nil || notsent.Tracked(req.Context()) {
		ctx = errmessage.With(limitkey.With(ctx, ""), nil)
		ctx = undocopt.With(basecheck.With(answerheader.Capture(ctx, nil), nil), nil)
		ctx = noretry.Without(notsent.Untrack(errcode.Without(ctx)))
	}

	// limiter.Wait is called inside attemptFn so retries also consume
	// a token. Without that, a burst of retries after a 502/429 would
	// blow past the limiter the moment the upstream comes back —
	// exactly the situation a client-side throttle should smooth out.
	attemptFn := func() error {
		if limiter != nil {
			waitCtx := ctx
			if routeKey != "" {
				waitCtx = limitkey.With(ctx, routeKey)
			}
			if err := limiter.Wait(waitCtx); err != nil {
				p.stage = "the client's rate limiter failed"

				return &retry.Final{Err: err}
			}
		}

		return c.attempt(p, &call, call.Clone(withResendCount(ctx, p.attempt)), v, expectedStatusCodes, r)
	}

	err = c.retry.Run(ctx, attemptFn)
	// Once for a call, after its last attempt and every hook of it.
	if p.report != nil {
		p.report()
		if watched == nil {
			p.seen.Done()
		}
	}

	return p.withOutcome(err, r)
}

// shouldRetry reports whether req may be automatically retried after a
// transient status. A request a sub-package marked with
// [noretry.With] is never retried: the method alone does not say
// whether an endpoint is safe to repeat, and neither the header nor
// [WithUnsafeRetries] overrides the mark. Otherwise
// GET/HEAD/PUT/DELETE/OPTIONS are retried (idempotent per HTTP
// semantics), and unmarked POST/PATCH only when the caller explicitly set
// Idempotency-Key or via [WithUnsafeRetries]. The header is the
// caller's statement that the endpoint deduplicates by it; only
// corp-api documents one (see [WithUnsafeRetries]).
func (c Client) shouldRetry(req *http.Request) bool {
	if noretry.Is(req.Context()) {
		return false
	}
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions:
		return true
	case http.MethodPost, http.MethodPatch:
		return readpost.Is(req) || c.unsafeRetries || req.Header.Get("Idempotency-Key") != ""
	default:
		return false
	}
}

// repeatable reports whether req, which [Client.shouldRetry] allows to retry
// after a status, may be sent again after a failure of the network too: a
// read, or a call with an Idempotency-Key. Such a failure leaves open whether
// the server got the request. For a DELETE, a PUT and a write under
// [WithUnsafeRetries] it is therefore returned to the caller.
func repeatable(req *http.Request) bool {
	return readOnly(req.Method) || readpost.Is(req) || req.Header.Get("Idempotency-Key") != ""
}

// sealed returns req as an attempt sends it: a write is repeated only by the
// SDK's own retries, and every attempt is counted. Asked after the hooks, because
// they may set a key. req itself is not changed. Call cancel once the answer is
// read.
func (c *Client) sealed(req *http.Request, r rules) (send *http.Request, cancel context.CancelFunc) {
	if !r.marked && (r.read || readOnly(req.Method)) {
		return req, func() {}
	}
	// net/http honors both spellings.
	_, key := req.Header["Idempotency-Key"]
	_, xKey := req.Header["X-Idempotency-Key"]
	keyed := key || xKey
	hasBody := req.Body != nil && req.Body != http.NoBody
	post := req.Method == http.MethodPost || req.Method == http.MethodPatch
	var replace bool
	switch {
	case hasBody:
		replace = r.marked || keyed || post && !c.unsafeRetries
	case post:
		// An empty body would show on the wire.
		replace = r.marked && keyed
	case req.Method == http.MethodDelete:
		replace = r.marked || keyed
	default:
		replace = r.marked
	}
	if replace {
		send = req.WithContext(req.Context())
		noretry.DisableReplay(send)

		return send, func() {}
	}

	return noretry.Guard(req)
}

// readOnly reports whether a request with method asks for no change, so
// that its outcome leaves nothing open.
func readOnly(method string) bool {
	switch method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions: // "" is GET to net/http
		return true
	default:
		return false
	}
}

// checkRequestHeaders follows net/http's transport checks. Once the
// transport has been called a failed write has an uncertain outcome.
func checkRequestHeaders(req *http.Request) error {
	if err := checkHeaderFields("header", req.Header); err != nil {
		return err
	}
	return checkHeaderFields("trailer", req.Trailer)
}

func checkHeaderFields(kind string, headers http.Header) error {
	for name, values := range headers {
		// RFC 9110 section 5.1: a field name is a nonempty token.
		if name == "" || strings.ContainsFunc(name, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
				strings.ContainsRune("!#$%&'*+-.^_`|~", r))
		}) {
			return fmt.Errorf("monobank: invalid request %s name", kind)
		}
		for _, value := range values {
			if strings.ContainsFunc(value, notInHeader) {
				if strings.EqualFold(name, "User-Agent") {
					return ErrInvalidUserAgent
				}
				// The name is a valid token here, so it is safe to quote.
				return fmt.Errorf("monobank: invalid value of request %s %s", kind, name)
			}
		}
	}
	return nil
}

// rules are what a call allows, asked before its first attempt.
type rules struct {
	marked bool // by [noretry.With]: sent once
	read   bool // a POST marked by [readpost.Mark]
	retry  bool // after a transient status
	repeat bool // after a request that got no answer too
	again  bool // after an answer that broke off too
	keyed  bool // it has an Idempotency-Key, the caller's and not a hook's
	// ownWords is of the calls of package repeated, which says itself what a 4xx
	// after an attempt that may have been carried out means.
	ownWords bool
}

// attempt sends req, its own copy of call, once. The URL of call is without
// the base URL's path prefix. A failure worth another attempt is a [*retry.Transient]: a
// transient status if r.retry, a failure of the network if r.repeat
// (r.again if the answer broke off), and a failure to connect whatever the
// request, one that is sent once included, if the transport can be relied
// on to report it.
func (c *Client) attempt(
	p *progress, call, req *http.Request, v any, expectedStatusCodes []int, r rules,
) error {
	if p.undo != nil {
		p.undo()
		p.undo = nil
	}
	p.earlier, p.pending, p.told = p.earlier || p.pending, false, false
	p.attempt++
	c.setDefaultHeaders(req)
	// A reader of its own: the transport consumes and closes it.
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return retry.NotPrepared(fmt.Errorf("get request body: %w", err))
		}
		req.Body = body
	}
	given := false // to the transport, which then closes the body
	defer func() {
		if !given && req.Body != nil {
			_ = req.Body.Close()
		}
	}()

	if err := c.authorize(call, req); err != nil {
		return retry.NotPrepared(err)
	}

	if c.onReq != nil {
		c.onReq(req)
	}
	err := checkRequestHeaders(req)
	if err == nil {
		if err = req.Context().Err(); err != nil {
			p.stage = "the context had ended"
		}
	}
	if err != nil {
		// Complete the hook pair, including tracing spans.
		if c.onResp != nil {
			c.onResp(nil, &attemptError{err: err, req: req})
		}
		return retry.NotPrepared(err)
	}
	if c.logger != nil {
		c.logger.Debug("monobank: sending request",
			slog.String("method", req.Method),
			slog.String("url", templateURL(req.URL)))
	}

	send, cancel := c.sealed(req, r)
	// Deferred before the response body is closed, so it runs after.
	defer cancel()
	send, conn := notsent.Watch(send)

	start := time.Now()
	notsent.Reached(p.ctx)
	p.report = nil
	given = true
	resp, rawErr := c.send(send)
	// Before the hook and the logger, which may panic. The hook may put another
	// body in place of this one.
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	// Here, where the outcome of each attempt is known: the retry loop
	// returns only the last one.
	unconnected := conn.None(rawErr, c.http)
	p.call.Attempted(unconnected)
	write := !readOnly(req.Method) && !r.read
	if write && !unconnected && (rawErr != nil || !notsent.Refusal(resp.StatusCode)) {
		notsent.Unsettled(p.ctx)
	}
	open := write && !unconnected && (rawErr != nil || mayBeDone(resp.StatusCode))
	notsent.Attempted(p.ctx, open)
	p.pending = open
	rawErr = noretry.GuardError(send, rawErr)
	dur := time.Since(start)
	err = transportError(rawErr, req.URL)

	if c.onResp != nil {
		hookErr := err
		if err != nil {
			hookErr = &attemptError{err: err, req: req}
		}
		c.onResp(resp, hookErr)
	}
	if c.logger != nil {
		if err != nil {
			c.logger.Warn("monobank: http error",
				slog.String("method", req.Method),
				slog.String("url", templateURL(req.URL)),
				slog.Duration("duration", dur),
				slog.Any("err", err))
		} else {
			c.logger.Debug("monobank: http response",
				slog.String("method", req.Method),
				slog.String("url", templateURL(req.URL)),
				slog.Int("status", resp.StatusCode),
				slog.Duration("duration", dur))
		}
	}

	if err != nil {
		if (r.repeat || unconnected) && p.ctx.Err() == nil {
			return &retry.Transient{RetryAfter: retry.NoHint, Cause: err}
		}

		return err
	}
	p.answered(c, req, call.URL, resp)

	if !slices.Contains(expectedStatusCodes, resp.StatusCode) {
		// The status is what matters here, so a longer body is cut, not
		// turned into a different error: errors.Is against the sentinels
		// and retries of 5xx and 429 keep working behind a proxy page.
		body, cut := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		if cut != nil {
			notsent.CutErrorBody(p.ctx)
		}
		apiErr, known := p.apiError(req, resp, body, expectedStatusCodes)
		if p.seen != nil && cut == nil {
			p.report = func() { p.seen.Refused(jsonfield.WithoutMark(body), known) }
		}
		if r.retry && retry.Temporary(resp.StatusCode) {
			return &retry.Transient{RetryAfter: retry.ParseHint(resp.Header), Cause: apiErr}
		}
		return apiErr
	}

	if p.header != nil {
		*p.header = resp.Header.Clone()
	}

	if failed := c.readBody(p, req, resp, v, write); failed != nil {
		if failed.refusal != nil {
			refused, _ := p.apiError(req, resp, failed.refusal, expectedStatusCodes)

			return refused
		}
		// The answer had an expected status, so the text says which it was.
		err := jsonfield.Unusable(fmt.Errorf("%s of %s %s (HTTP %d): %w",
			failed.doing, req.Method, templateURL(req.URL), resp.StatusCode, failed.cause))
		// A caller that gave a writer sees what came and says it in its own words.
		_, p.told = v.(io.Writer)
		if failed.cut && r.again && p.ctx.Err() == nil {
			return &retry.Transient{RetryAfter: retry.NoHint, Cause: err}
		}

		return err
	}

	return nil
}

// apiError is the error of an answer to req whose body came. known says that the
// body is an error of the API.
func (p *progress) apiError(req *http.Request, resp *http.Response, came []byte, expectedStatusCodes []int) (apiErr *APIError, known bool) {
	body := jsonfield.WithoutMark(came)
	parsed := parseErrorBody(body)
	apiErr = &APIError{
		Method:              req.Method,
		URL:                 req.URL.String(),
		StatusCode:          resp.StatusCode,
		ExpectedStatusCodes: expectedStatusCodes,
		ErrorDescription:    parsed.ErrorDescription,
		ErrorCode:           parsed.ErrorCode,
		Body:                came,
		TraceID:             resp.Header.Get("Trace-Id"),
		page:                isHTML(resp.Header),
	}
	known = parsed != (errorBody{})
	if read := p.errorMessage; read != nil {
		code, text := read(body)
		if known = code != "" || text != ""; known {
			apiErr.ErrorCode = banktext.First(code, maxErrorCodeCharacters)
			apiErr.ErrorDescription = text
		}
	}
	if retryAfter := retry.ParseHint(resp.Header); retryAfter > 0 {
		apiErr.RetryAfter = retryAfter
	}

	return apiErr, known
}

// withOutcome adds to err, with which a call that changes something ended,
// that the operation may have been done, if an attempt leaves that open, and
// marks it for [MayHaveBeenDone]. A caller with words of its own (told) gets
// the mark alone.
func (p *progress) withOutcome(err error, r rules) error {
	var answer *APIError
	note := "; the operation may have been done"
	switch {
	case err == nil:
		return nil
	case p.told && (p.pending || p.earlier):
		return p.call.LeaveOpen(err)
	case p.told:
		return err
	case p.pending:
	case !p.earlier:
		return err
	case r.ownWords && errors.As(err, &answer) && answer.StatusCode >= 400 && answer.StatusCode <= 499:
		return err
	default:
		note += " by an earlier attempt"
	}
	if r.keyed {
		note += ": repeat it only with the same Idempotency-Key"
	}

	return p.call.LeaveOpen(fmt.Errorf("%w%s", err, note))
}

// mayBeDone reports whether a write that got an answer with status may have
// been carried out. Unlike [notsent.Refusal] it takes a 429 for a refusal.
func mayBeDone(status int) bool {
	return status < 400 || status == http.StatusRequestTimeout || status >= 500
}

// blank reports whether what a decoder has read and not used is only space.
func blank(rest io.Reader) bool {
	b, err := io.ReadAll(rest)

	return err == nil && len(bytes.TrimSpace(b)) == 0
}

// answerError is a failure to read an answer: what was being done, and why
// it failed.
type answerError struct {
	doing string
	cause error
	// cut says that the body broke off and that the next attempt can start
	// anew. A body over the limit is not cut: the next one would be as long.
	cut bool
	// refusal is a whole body with an errCode, an errorCode or an
	// errorDescription that is an error.
	refusal []byte
}

// readBody reads the body of a response with an expected status into v
// (see [Client.Do] for the modes). Its errors go through [transportError],
// as transport errors do. write says that the request changes something.
func (c *Client) readBody(p *progress, req *http.Request, resp *http.Response, v any, write bool) *answerError {
	limit := c.maxResponseSize()
	body := &limitedReader{r: resp.Body, left: limit, limit: limit}
	// Draining lets net/http reuse the connection. It goes through the
	// limit too, so a body that never ends cannot keep the call busy.
	drain := func() { _, _ = io.Copy(io.Discard, body) }

	// 204 and the answer to HEAD have no body by definition.
	if resp.StatusCode == http.StatusNoContent || req.Method == http.MethodHead {
		drain()
		return nil
	}

	// An error status that the caller expects is the caller's to read: an
	// errCode is no surprise there.
	success := resp.StatusCode < http.StatusMultipleChoices

	switch out := v.(type) {
	case nil:
		b, err := io.ReadAll(body)
		read := jsonfield.WithoutMark(b)
		if err != nil && !jsonfield.Whole(read) {
			if !write {
				return nil // a read without a result: there is nothing to miss
			}
			// The bank says "done" with the whole answer: the part that did not
			// come could have held an error.
			return &answerError{doing: "read response body", cause: transportError(err, req.URL), cut: body.cut()}
		}
		if p.errcode.Refused(read, nil, success) {
			return &answerError{refusal: b}
		}
		return nil
	case *[]byte:
		b, err := io.ReadAll(body)
		read := jsonfield.WithoutMark(b)
		if err != nil && !(write && jsonfield.Whole(read)) {
			return &answerError{doing: "read response body", cause: transportError(err, req.URL), cut: body.cut()}
		}
		if p.errcode.Refused(read, v, success) {
			return &answerError{refusal: b}
		}
		*out = b // as it came: it may be a file
		return nil
	case io.Writer:
		// The next attempt must not add to what this one wrote.
		back, _ := v.(interface {
			Len() int
			Truncate(n int)
		})
		had := 0
		if back != nil {
			had = back.Len()
			p.undo = func() { back.Truncate(had) }
		}
		n, err := io.Copy(out, body)
		// A writer that shows what it got is checked as a model is.
		if got, ok := v.(interface{ Bytes() []byte }); ok {
			if b := got.Bytes(); had <= len(b) {
				b = b[had:]
				if p.errcode.Refused(jsonfield.WithoutMark(b), v, success) {
					b = bytes.Clone(b)
					if back != nil {
						back.Truncate(had)
					}
					return &answerError{refusal: b}
				}
			}
		}
		if err != nil {
			again := body.cut() && (n == 0 || back != nil)
			// A package that takes what came needs no other answer.
			if part, ok := v.(interface{ WholeAnswer() bool }); ok && part.WholeAnswer() {
				again = false
			}
			return &answerError{doing: "copy response body", cause: transportError(err, req.URL), cut: again}
		}
		return nil
	default:
		// Decode gives io.EOF only when the body has no JSON value at
		// all; a value cut short is io.ErrUnexpectedEOF. Content-Length:
		// 0 and an empty chunked body thus end up here alike.
		const doing = "decode response"
		_, unneeded := v.(*errcode.Unneeded)
		// A result that keeps what came of an answer that is no JSON as a whole.
		part, _ := v.(interface{ ReadPart(body []byte) })
		var value json.RawMessage
		in := &jsonfield.MarkSkipper{R: body}
		if write {
			// What came before a break counts only if it is whole.
			b, err := io.ReadAll(body)
			read := jsonfield.WithoutMark(b)
			if part != nil && !json.Valid(read) {
				part.ReadPart(read)
			}
			if err != nil && !jsonfield.Whole(read) {
				return &answerError{doing: doing, cause: transportError(err, req.URL), cut: body.cut()}
			}
			in.R = bytes.NewReader(b)
		}
		dec := json.NewDecoder(in)
		if err := dec.Decode(&value); err != nil {
			if errors.Is(err, io.EOF) {
				if unneeded {
					return nil
				}

				return &answerError{doing: doing, cause: ErrEmptyResponse}
			}
			again := body.cut()
			if _, notJSON := errors.AsType[*json.SyntaxError](err); notJSON {
				// Nothing to report of a page that broke off. A server that sends
				// no end holds the call here as after valid JSON: until the body
				// limit, the context or the time-out of the attempt ends the wait.
				// Such a page is not asked for again, broken off or not.
				if drain(); !body.cut() {
					p.decoded(v, nil, err)
				}
			}

			return &answerError{doing: doing, cause: transportError(jsonfield.NotJSON(err), req.URL), cut: again}
		}
		if p.errcode.Refused(value, v, success) {
			if in.Skipped {
				value = jsonfield.WithMark(value)
			}
			return &answerError{refusal: value}
		}
		if string(value) == "null" {
			if _, raw := v.(*json.RawMessage); !raw && !unneeded {
				p.decoded(v, value, errNullAnswer)

				return &answerError{doing: doing, cause: errNullAnswer}
			}
		}
		// The value is whole here. What ends the body after it, a broken
		// connection included, does not take it back.
		var more json.RawMessage
		if err := dec.Decode(&more); err == nil || !blank(dec.Buffered()) {
			p.decoded(v, nil, errDataAfterJSON)

			return &answerError{doing: doing, cause: errDataAfterJSON}
		}
		drain()
		read := jsonfield.Unmarshal
		if p.errcode != 0 { // a call of the SDK, not of the application
			read = lenient.Unmarshal
		}
		err := read(value, v)
		p.decoded(v, value, err)
		if err != nil {
			return &answerError{doing: doing, cause: errcode.In(value, err)}
		}

		return nil
	}
}

// decoded keeps that body was decoded into v, or why it was not, to be
// reported after the last attempt.
func (p *progress) decoded(v any, body []byte, err error) {
	if _, raw := v.(*json.RawMessage); !raw && p.seen != nil {
		p.report = func() { p.seen.Decoded(v, body, err) }
	}
}

// errNullAnswer and errDataAfterJSON are answers with an expected status
// that do not hold the one JSON value the call was made for.
var (
	errNullAnswer    = fmt.Errorf("%w: the answer is null", ErrEmptyResponse)
	errDataAfterJSON = errors.New("data after the JSON value")
)

// defaultMaxResponseSize is the limit of [WithMaxResponseSize] when the
// option is not used. It is far above any statement page or PDF the
// APIs return and still keeps a runaway answer from taking the
// process's memory.
const defaultMaxResponseSize = 64 << 20

// maxResponseSize returns the limit set by [WithMaxResponseSize], or
// defaultMaxResponseSize.
func (c *Client) maxResponseSize() int64 {
	if c.maxBody <= 0 {
		return defaultMaxResponseSize
	}

	return c.maxBody
}

// limitedReader reads at most limit bytes from r and then fails with
// [ErrResponseTooLarge] if r has more. Unlike [io.LimitReader] it tells
// a body of exactly limit bytes from a longer one.
type limitedReader struct {
	r     io.Reader
	left  int64
	limit int64
	err   error // that ended the body, io.EOF included
}

// cut reports whether the body broke off.
func (l *limitedReader) cut() bool {
	return l.err != nil && l.err != io.EOF && !errors.Is(l.err, ErrResponseTooLarge) //nolint:errorlint // io.EOF is never wrapped here
}

func (l *limitedReader) Read(p []byte) (int, error) {
	n, err := l.read(p)
	if err != nil {
		l.err = err
	}

	return n, err
}

func (l *limitedReader) read(p []byte) (int, error) {
	if l.left <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, fmt.Errorf("%w: more than %d bytes", ErrResponseTooLarge, l.limit)
		}

		return 0, err
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)

	return n, err
}

// addPathPrefix puts the path of base in front of the path of u, which
// was resolved against the scheme and host of base. Escaping is kept,
// so an id escaped with url.PathEscape still reaches the server as one
// segment.
func addPathPrefix(u, base *url.URL) error {
	prefix := strings.TrimSuffix(base.EscapedPath(), "/")
	if prefix == "" {
		return nil
	}
	escaped := prefix + u.EscapedPath()
	p, err := url.PathUnescape(escaped)
	if err != nil {
		return fmt.Errorf("%w: base URL path: %v", ErrInvalidURL, err)
	}
	u.Path, u.RawPath = p, escaped

	return nil
}

// checkToken refuses a token that cannot be one before the call takes a slot
// of the limiter. Only an authorizer that does nothing but set a token is
// asked: another one may sign, which belongs to an attempt.
func (c *Client) checkToken(req *http.Request) error {
	if c.auth == nil {
		return nil
	}
	switch (*c.auth).(type) {
	case auth.Personal, interface{ OnlySetsToken() }:
		probe := req.WithContext(req.Context())
		probe.Header = http.Header{}
		if err := (*c.auth).SetAuth(probe); err != nil {
			return fmt.Errorf("SetAuth: %w", err)
		}
	}

	return nil
}

// setDefaultHeaders sets the headers that the call did not.
func (c *Client) setDefaultHeaders(req *http.Request) {
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	if req.Header.Get("Content-Type") == "" && req.Body != nil && req.Body != http.NoBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", cmp.Or(c.userAgent, UserAgent()))
	}
}

// errNoAnswer is of an [HTTPDoer] that returns nothing at all.
var errNoAnswer = errors.New("the HTTP client returned neither a response nor an error")

// send gives req to the HTTP client. A response has a body, and there is an
// error if there is no response.
func (c *Client) send(req *http.Request) (resp *http.Response, err error) {
	if h, ok := c.http.(*http.Client); ok {
		return transport.Do(h, req)
	}
	resp, err = c.http.Do(req)
	switch {
	case resp == nil && err == nil:
		return nil, errNoAnswer
	case resp != nil && resp.Body == nil:
		// A copy: the answer may be one that the doer keeps.
		answer := *resp
		answer.Body = http.NoBody
		resp = &answer
	}

	return resp, err
}

// transportError is err, of sending a request to reqURL or of reading its
// answer, as the caller gets it.
func transportError(err error, reqURL *url.URL) error {
	return redact.Cut(redactError(err, reqURL))
}

// authorize authorizes req for one attempt.
// It runs on every attempt, after the limiter wait and the backoff that
// came before it: the corporate signature carries X-Time, and the bank
// refuses one that is too old. The authorizer sees the path without the
// base URL's prefix; the prefix goes on afterwards. call keeps the headers for
// the next attempt, as [auth.Authorizer] promises: one that sets an id if there
// is none gives a call one id.
func (c *Client) authorize(call, req *http.Request) error {
	if c.auth != nil && *c.auth != nil {
		if err := (*c.auth).SetAuth(req); err != nil {
			return fmt.Errorf("SetAuth: %w", err)
		}
		if _, public := (*c.auth).(auth.Public); !public {
			call.Header = req.Header.Clone()
		}
	}

	return addPathPrefix(req.URL, c.baseURL)
}

// resendKey is the context key for the number of a repeat, an int from 1, in the
// request of its attempt: a request hook sees one attempt and cannot tell which.
// otelmonobank has the same key. An unnamed struct type with an exported field
// is one type in both modules, so it needs no version of this one to build.
var resendKey any = struct{ MonobankResendCount struct{} }{}

// withResendCount returns ctx for an attempt after n others. A first attempt has
// no number; the 0 hides that of another call, whose hook made this one with
// the context of its request.
func withResendCount(ctx context.Context, n int) context.Context {
	if n == 0 && ctx.Value(resendKey) == nil {
		return ctx
	}

	return context.WithValue(ctx, resendKey, n)
}

// attemptError is what response hooks get on a transport failure. The
// hook has no response to read the request from, and integrations that
// hook several requests at once (otelmonobank) need to know whose
// failure it is. Only the hooks see this type; Do returns err itself.
type attemptError struct {
	err error
	req *http.Request
}

func (e *attemptError) Error() string { return e.err.Error() }
func (e *attemptError) Unwrap() error { return e.err }

// Request returns the request of the attempt that failed.
func (e *attemptError) Request() *http.Request { return e.req }
