// Package jar is the client for two public (no-auth) monobank
// endpoints that return information about "jars":
//
//   - GET  https://api.monobank.ua/bank/jar/{longJarId} returns the
//     full info for a jar by its "long" identifier.
//   - POST https://send.monobank.ua/api/handler looks up a jar by the
//     clientId from a share link (https://send.monobank.ua/jar/<id>, see
//     [ParseShareLink]);
//     the response carries longJarId/extJarId for later use with
//     [Client.ByLongID].
//
// Neither endpoint is in monobank's published specs; both are known
// only from community notes (the pinned message in the @api_mono_chat
// channel and community-maintained docs such as
// https://github.com/andrew-demb/monobank-api-community-docs). monobank
// support (December 2026) said there is no API for jars, so the package
// relies on the public jar page and these community-documented
// endpoints. Their shape, error format and limits can change without
// notice. This is a read-only API: jars cannot be created or edited
// through it.
//
// [PayLink] is a separate thing: it builds, without any request, the
// link that opens a jar's top-up page with an amount and a comment
// filled in. It is as unofficial as the endpoints above.
//
// The rate limits on send.monobank.ua are more aggressive than those
// on /bank/jar — for repeated requests, cache longJarId and use only
// /bank/jar. A request over the limit fails with [ErrRateLimited].
//
// # Retries
//
// [Client.ByLongID], a GET, and [Client.ByShortID], a POST, repeat
// themselves on a 429 or a 5xx answer, but not a 501 or a 505: 3 attempts in total, a pause that
// starts from a base of 500 ms, with jitter, and grows, at most 30 s, as
// the shared client of the SDK does. [WithRetry] changes the numbers, and
// WithRetry(1, 0, 0) turns retries off. The SDK treats the POST as a
// read, so it may be sent more than once; [PayLink] sends nothing. Each
// attempt has its own timeout, so bound the whole call with a context
// deadline.
//
// # Selling through a jar
//
// A jar is for fundraising, such as a charity event where a donation
// gets you a ticket. Taking payment for goods or services on a jar is
// not an official way to accept payments, and accepting payments is
// regulated by the National Bank of Ukraine. Don't sell through a jar;
// if you do, that is on your conscience. To sell, use the acquiring
// package.
//
// # Error text
//
// An error from the transport (a failed request or read) has the
// request URL scrubbed by the package, and in [Client.ByLongID] the jar
// id in it. The short clientId of [Client.ByShortID] travels in the
// request body and is not scrubbed. The text the bank sends in a
// non-success answer, [APIError.ErrText], is not scrubbed either: jar
// links are public by design, so the package does not strip them from
// it. It is escaped and cut, see [APIError.Error].
//
// A jar id that is not UTF-8 is an error, and nothing is sent.
//
// # Logs
//
// [Info] and [SendInfo] in slog and in fmt show the id, amounts, goal
// and status of a jar. The title or name, the description, the owner's
// name and the images are reduced to whether they are set. Read the
// fields to show them to a user; JSON is not masked.
package jar

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/baseurl"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// Default endpoints — override via [WithAPIBaseURL] /
// [WithSendBaseURL].
const (
	defaultAPIBaseURL  = "https://api.monobank.ua"
	defaultSendBaseURL = "https://send.monobank.ua"
)

// ErrNotFound indicates the jar does not exist or the ID is invalid:
// a 404, or a 400 with errCode DEFAULT_ERROR and errText "invalid
// alias" from api.monobank.ua. The error also wraps the [*APIError]. A missing
// short id is not ErrNotFound: send.monobank.ua currently answers it with a 200
// and errCode 7014, whose text it also uses for a temporary failure; see
// [Client.ByShortID].
var ErrNotFound = errors.New("jar: not found")

// ErrRateLimited indicates the bank refused the request as over its
// limit: any 429 from the jar endpoints (also one from a proxy in front
// of them), or an answer with errCode TMR, which comes with a 429 and
// with a 200 as well. The error also wraps the [*APIError], so the
// status, code and text stay reachable with errors.As. A 200 with TMR
// is an error even when its body carries jar fields: [Client.ByLongID]
// and [Client.ByShortID] return no jar with it. A 429 is retried first, as
// [WithRetry] describes; a 200 with TMR is returned as it came. Wait before
// calling again.
var ErrRateLimited = errors.New("jar: rate limited")

// ErrEmptyJarID indicates that an empty or blank longJarID was passed to
// [Client.ByLongID].
var ErrEmptyJarID = errors.New("jar: empty longJarID")

// ErrEmptyClientID indicates that an empty or blank clientID was passed to
// [Client.ByShortID].
var ErrEmptyClientID = errors.New("jar: empty clientID")

// ErrInvalidClientID indicates that the clientID passed to
// [Client.ByShortID] is not ASCII letters and digits only, a whole share
// link for example; [ParseShareLink] takes the id out of a link. The error
// text does not repeat the value.
var ErrInvalidClientID = errors.New("jar: clientID must be ASCII letters and digits only")

// ErrInvalidUserAgent is returned by [New] when the application part given
// to [WithUserAgentPrefix] is empty or only spaces and tabs, or has a
// character other than a space and visible ASCII. The error text does not
// repeat the value.
var ErrInvalidUserAgent = errors.New("jar: invalid User-Agent")

// ErrInsecureBaseURL indicates [WithAPIBaseURL] / [WithSendBaseURL]
// received an http:// URL on a non-loopback host. Jar endpoints are
// public, but a man-in-the-middle on an http connection can spoof
// balances and owner names. Use [WithInsecureBaseURL] to opt in for
// debugging through a recorded proxy.
var ErrInsecureBaseURL = errors.New("jar: base URL must be https for non-loopback hosts")

// ErrInvalidBaseURL is returned by [New] when [WithAPIBaseURL] or
// [WithSendBaseURL] was given something other than an absolute URL with a
// host, or one with user info, a query, a fragment or a port outside
// 1..65535. The error text does not repeat the value.
var ErrInvalidBaseURL = errors.New("jar: invalid base URL")

// MaxResponseBytes is the cap on response size. Jar-endpoint bodies
// are tiny (<10 KiB); 1 MiB leaves plenty of headroom. A 200 with a longer body
// is an error wrapping [monobank.ErrResponseTooLarge] and the [*APIError].
const MaxResponseBytes = 1 << 20

// APIError is a non-success response from either jar endpoint. The
// error format of these undocumented endpoints is itself undocumented:
// send.monobank.ua has been seen to answer {errCode, errText}, while
// api.monobank.ua's documented format is {errorDescription}. Whichever
// fields the body carries are filled; Body always holds the raw
// response (up to [MaxResponseBytes]). [APIError.Error] never includes
// Body: a proxy page or a partial answer can carry personal data, and
// error text tends to end up in logs.
//
// ErrText and ErrorDescription are the bank's own text and are printed
// escaped (see [APIError.Error]), but not scrubbed: jar links are public
// by design, so a link or jar id the bank repeats there reaches the error
// text. Only errors from the transport are scrubbed, of the request URL
// and, in [Client.ByLongID], the jar id.
//
// fmt with every verb and slog print the text of Error, and encoding/json
// writes the fields without Body, with each text cut as in Error. A type
// that embeds *APIError gets its Format, LogValue and MarshalJSON too, so it
// prints as the APIError alone: give it methods of its own, or keep the error
// in a named field and return it from Unwrap.
type APIError struct {
	StatusCode int
	// ErrCode is the errorCode field or, when that is blank or absent, errCode.
	// A string is kept as it is and a number as the text it was written with (5
	// is "5", 5.0 is "5.0", 1e3 is "1e3"), as in acquiring and
	// monobank.APIError. It is empty when the body has neither or has null, a
	// boolean, an object or an array there; the raw value is then only in Body.
	// The name of the field matches in any letter case (ERRCODE too), and when
	// it is repeated the last one decides, whatever its type. A code longer
	// than 512 characters (not bytes) is cut to its first 512, as in
	// monobank.APIError. The code TMR is [ErrRateLimited] at any status, a 200
	// included, because the bank has been seen to send it with one.
	ErrCode string `json:"errCode"`
	ErrText string `json:"errText"`
	// ErrorDescription is the errorDescription field, the error format
	// api.monobank.ua documents for its other endpoints.
	ErrorDescription string `json:"errorDescription"`
	// Body is the raw response body.
	Body []byte `json:"-"`
}

// Error implements error. It holds the status, the error code and the
// error text the bank sent, but not the raw body. Nothing is scrubbed.
//
// The code and the text are printed so that they stay on one line and
// readable in logs: control characters, the line and paragraph separators
// U+2028 and U+2029 and characters that are not drawn (zero-width ones,
// bidirectional controls) are written as \n, \r, \t or \u{202e}, and a
// backslash as \\; other text, Ukrainian included, is printed as it is.
// The text is cut to its first 512 characters, with an ellipsis. The
// fields are not escaped, and ErrText, ErrorDescription and Body are not
// cut to this limit.
func (e *APIError) Error() string {
	detail := e.ErrText
	if detail == "" {
		detail = e.ErrorDescription
	}
	msg := fmt.Sprintf("jar: %d", e.StatusCode)
	if e.ErrCode != "" {
		msg += " " + banktext.Escape(e.ErrCode)
	}
	if detail != "" {
		msg += ": " + banktext.Line(detail)
	}

	return msg
}

// Is reports whether the status is that of target, one of
// [monobank.ErrUnauthorized], [monobank.ErrForbidden], [monobank.ErrNotFound]
// and [monobank.ErrTooManyRequests].
func (e *APIError) Is(target error) bool {
	return (&monobank.APIError{StatusCode: e.StatusCode}).Is(target)
}

// LogValue implements [slog.LogValuer] with the text of Error.
func (e APIError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// Format prints the text of Error for every verb, %#v included.
func (e APIError) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// MarshalJSON writes the fields without Body, with each text cut as in Error.
func (e APIError) MarshalJSON() ([]byte, error) {
	type fields APIError // without this method
	e.ErrCode, e.ErrText = banktext.Short(e.ErrCode), banktext.Short(e.ErrText)
	e.ErrorDescription = banktext.Short(e.ErrorDescription)

	return json.Marshal(fields(e))
}

// scrubURL returns err's chain without the request URL, the jar id or
// the userinfo of the base URL: a jar id is enough to look the jar up,
// a base URL may carry userinfo, and error text tends to end up in
// logs. The request URL, as built or as http.Client shows it, becomes
// safeURL; the URL of a *url.Error for another request (a redirect
// target, a nested client in a custom transport) keeps only scheme and
// host. See [redact.Error] for what stays reachable with errors.Is and
// errors.As.
//
// It is applied to errors from the transport only, and only
// [Client.ByLongID] passes it the jar id: the short clientId of
// [Client.ByShortID] is in the request body, which it does not see. The
// text the bank sends in an [*APIError] is not scrubbed.
func scrubURL(err error, reqURL, safeURL string, secrets ...string) error {
	if err == nil {
		return nil
	}
	type replacement struct{ from, to string }
	var reps []replacement
	add := func(from, to string) {
		// Shorter strings match too much unrelated text.
		if len(from) >= 4 && from != to {
			reps = append(reps, replacement{from, to})
		}
	}
	req, reqErr := url.Parse(reqURL)
	addURL := func(raw string) {
		u, perr := url.Parse(raw)
		if perr != nil {
			add(raw, redact.URL(raw))
			return
		}
		to := redact.URL(raw)
		if raw == reqURL || (reqErr == nil && u.Host == req.Host && u.Path == req.Path) {
			to = safeURL
		}
		add(raw, to)
		add(u.String(), to)
		add(u.Redacted(), to)
		if u.User != nil {
			add(u.User.String(), redact.Mask)
			add(u.User.Username(), redact.Mask)
			if p, ok := u.User.Password(); ok {
				add(p, redact.Mask)
			}
		}
	}
	addURL(reqURL)
	for _, raw := range redact.URLErrorURLs(err) {
		addURL(raw)
	}
	for _, s := range secrets {
		add(s, redact.Mask)
		add(url.PathEscape(s), redact.Mask)
	}
	// At each position the longest match wins, so a full URL becomes
	// safeURL rather than having only its parts masked.
	slices.SortStableFunc(reps, func(a, b replacement) int { return cmp.Compare(len(b.from), len(a.from)) })
	pairs := make([]string, 0, 2*len(reps))
	for _, r := range reps {
		pairs = append(pairs, r.from, r.to)
	}
	r := strings.NewReplacer(pairs...)

	return redact.Cut(redact.Error(err, r.Replace))
}

// Info is the stable subset of fields from /bank/jar/{longJarId}.
//
// Amount is in minor units of the currency (kopecks for UAH).
// Currency is the ISO 4217 numeric code (980 = UAH), 1 to 999: an answer with
// another number is an error.
//
// In logs and fmt output it is masked: see [Info.LogValue].
type Info struct {
	JarID     string `json:"jarId"`
	Title     string `json:"title"`
	OwnerName string `json:"ownerName"`
	OwnerIcon string `json:"ownerIcon"`
	Amount    int64  `json:"amount"`
	// Goal is 0 when the jar has none, and when it could not be read.
	Goal     int64 `json:"goal"`
	Currency int   `json:"currency"`
	// Description is the owner's text about the jar, empty without one.
	Description string `json:"description"`
	// Closed reports that the owner closed the jar. False can also mean
	// that this is not known: see HasClosed.
	Closed bool `json:"closed"`
	// HasClosed reports that the answer of [Client.ByLongID] had closed as
	// true or false. It is not part of the JSON, so an Info that was
	// encoded and decoded again has it false.
	HasClosed bool `json:"-"`
}

// Money returns the jar's collected Amount as a typed [money.Money]
// with the currency attached — mirroring [bank.Jar] so the standalone
// jar package participates in the same typed-money model.
func (i Info) Money() money.Money {
	return money.New(i.Amount, currency.Code(i.Currency))
}

// GoalMoney returns the jar's Goal as a typed [money.Money]. A zero
// Goal means the jar has no target set, or one that could not be read.
func (i Info) GoalMoney() money.Money {
	return money.New(i.Goal, currency.Code(i.Currency))
}

// SendInfo is the subset of fields from send.monobank.ua/api/handler
// (c="hello"). This endpoint returns a different format from
// /bank/jar — the field names differ, so we keep a separate type.
//
// A field that could not be read, because its JSON type is another one, is
// zero, JarGoal included; HasJarAmount tells that of the balance.
//
// In logs and fmt output it is masked: see [SendInfo.LogValue].
type SendInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Avatar      string `json:"avatar"`
	JarAmount   int64  `json:"jarAmount"`
	JarGoal     int64  `json:"jarGoal"`
	JarStatus   string `json:"jarStatus"`
	IsTrusted   bool   `json:"isTrusted"`
	// OwnerName is the owner as the jar's page shows it: personal data.
	OwnerName string `json:"ownerName"`
	// Currency is the ISO 4217 numeric code (980 = UAH) of JarAmount and
	// JarGoal. The endpoint sends it as text ("980"); a number and an
	// alpha-3 name are read too. It is 0 when the answer has no currency
	// or one that cannot be read, a number outside 1 to 999 included.
	Currency int `json:"currency"`
	// HasJarAmount reports that the answer had jarAmount, so that a
	// missing balance is not taken for an empty jar. It is set when an
	// answer is decoded and is not part of the JSON: a SendInfo encoded
	// without a balance has jarAmount 0 and reads back with HasJarAmount
	// true.
	HasJarAmount bool `json:"-"`
	// LongJarID/ExtJarID is the field for subsequent interaction with
	// /bank/jar. Different API versions ship it under different names;
	// we fill it from extJarId or longJarId, whichever appears in the
	// body first (see UnmarshalJSON).
	LongJarID string `json:"-"`
}

type rawSendInfo SendInfo

// sendAnswer is what [SendInfo.UnmarshalJSON] reads.
type sendAnswer struct {
	rawSendInfo
	LongJarID   string           `json:"longJarId"`
	ExtJarID    string           `json:"extJarId"`
	JarAmount   *int64           `json:"jarAmount"`
	Currency    sentCurrency     `json:"currency"`
	Name        optional[string] `json:"name"`
	Description optional[string] `json:"description"`
	Avatar      optional[string] `json:"avatar"`
	JarGoal     optional[int64]  `json:"jarGoal"`
	JarStatus   optional[string] `json:"jarStatus"`
	IsTrusted   optional[bool]   `json:"isTrusted"`
	OwnerName   optional[string] `json:"ownerName"`
}

// UnmarshalJSON extracts longJarId/extJarId — different versions
// use different field names — reads the currency as text or as a number,
// notes whether jarAmount is there, and leaves a field that the caller can
// do without empty when its JSON type is another one.
func (s *SendInfo) UnmarshalJSON(data []byte) error {
	var aux sendAnswer
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*s = aux.sendInfo()

	return nil
}

func (aux *sendAnswer) sendInfo() (s SendInfo) {
	s = SendInfo(aux.rawSendInfo)
	if aux.JarAmount != nil {
		s.JarAmount, s.HasJarAmount = *aux.JarAmount, true
	}
	s.Currency = int(aux.Currency)
	s.Name, s.Description, s.Avatar = aux.Name.V, aux.Description.V, aux.Avatar.V
	s.JarGoal, s.JarStatus = aux.JarGoal.V, aux.JarStatus.V
	s.IsTrusted, s.OwnerName = aux.IsTrusted.V, aux.OwnerName.V
	switch {
	case strings.TrimSpace(aux.LongJarID) != "":
		s.LongJarID = aux.LongJarID
	case strings.TrimSpace(aux.ExtJarID) != "":
		s.LongJarID = aux.ExtJarID
	}

	return s
}

// sentCurrency reads a currency sent as a JSON string or number, and
// gives 0 for anything that names none: the endpoint is undocumented, and
// the rest of the answer is still of use.
type sentCurrency int

func (c *sentCurrency) UnmarshalJSON(raw []byte) error {
	text := string(raw)
	var s string
	if json.Unmarshal(raw, &s) == nil {
		text = s
	}
	code, _ := currency.Parse(text)
	*c = sentCurrency(code)

	return nil
}

// Option is a functional option for the [New] constructor.
type Option func(*Client)

// WithHTTPClient installs a custom *http.Client (default is an
// *http.Client with a 60-second timeout, which applies to each attempt
// of a retried call). A nil client is ignored, as in
// [monobank.WithHTTPClient]. The client keeps a copy of h with
// CheckRedirect replaced, and leaves h unchanged: the jar endpoints do
// not redirect, so the client does not follow redirects, and a 3xx
// answer is returned as an [*APIError].
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) {
		if h == nil {
			return
		}
		cp := *h
		cp.CheckRedirect = noRedirect
		c.h = &cp
	}
}

// noRedirect is the CheckRedirect of the client's *http.Client: the
// jar endpoints do not redirect, so a request stops at the first
// answer, as in the other clients of the SDK.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// WithAPIBaseURL overrides the base URL for api.monobank.ua. Mainly
// for tests via httptest.Server. The jar endpoint is public, but a
// custom http proxy between the client and Mono can substitute the
// response (owner info, jar balance), so [New] refuses http:// URLs
// pointing at non-loopback hosts with [ErrInsecureBaseURL]. Opt out
// via [WithInsecureBaseURL] for a debugging proxy.
func WithAPIBaseURL(u string) Option {
	return func(c *Client) { c.apiBase = u; c.baseURLSet = true }
}

// WithSendBaseURL overrides the base URL for send.monobank.ua. Same
// scheme guard as [WithAPIBaseURL].
func WithSendBaseURL(u string) Option {
	return func(c *Client) { c.sendBase = u; c.baseURLSet = true }
}

// WithInsecureBaseURL allows http:// URLs on non-loopback hosts for
// [WithAPIBaseURL] / [WithSendBaseURL]. Default false. Order is
// irrelevant — [New] resolves the bypass before evaluating the
// scheme guard.
func WithInsecureBaseURL(allow bool) Option {
	return func(c *Client) { c.allowInsecureBaseURL = allow }
}

// WithUserAgentPrefix puts the application's own part in front of the
// User-Agent of every request, so that monobank support can tell its
// requests from those of other users of the SDK. By default the header is
// [monobank.UserAgent]; with "acme-receipts/2.1.0" it is
// "acme-receipts/2.1.0 go-monobank-sdk/vX.Y.Z (linux; go1.26.2)", and the
// SDK's part always stays.
//
// Give the application's name and version. The bank sees and may keep the
// value, so it must not hold a token, another secret or personal data.
//
// Spaces and tabs around the part are dropped. What is left has to be
// visible ASCII, spaces inside allowed: [New] refuses an empty part and one
// with any other character, a letter outside ASCII, a tab or a line break
// included, with [ErrInvalidUserAgent]. Parentheses make a comment in this
// header; that they are balanced is not checked and is yours to see to.
//
// To replace the header, set it in the Transport of the client given to
// [WithHTTPClient]: it has the last word.
func WithUserAgentPrefix(app string) Option {
	return func(c *Client) { c.userAgent, c.userAgentErr = useragent.With(app) }
}

// Client is the read-only client for the two public jar endpoints.
// Build one via [New]. No authorization — both endpoints are public.
type Client struct {
	h                    *http.Client
	apiBase              string
	sendBase             string
	baseURLSet           bool // by the application, for the reports
	allowInsecureBaseURL bool
	retry                retry.Policy
	// userAgent is the header of every request. userAgentErr is why the
	// last WithUserAgentPrefix was refused, for New to return.
	userAgent    string
	userAgentErr error
}

// New returns a client with a 60-second default timeout per attempt that
// does not follow redirects, and that retries [Client.ByLongID] and
// [Client.ByShortID] by default (see [WithRetry]). It returns an error
// when [WithAPIBaseURL] / [WithSendBaseURL] were given an http:// URL on
// a non-loopback host (override with [WithInsecureBaseURL]) or one that is
// not a plain absolute URL ([ErrInvalidBaseURL]), or when
// [WithUserAgentPrefix] was given a value that cannot be sent.
func New(opts ...Option) (*Client, error) {
	c := &Client{
		h:         &http.Client{Transport: transport.Default, Timeout: transport.Timeout, CheckRedirect: noRedirect},
		apiBase:   defaultAPIBaseURL,
		sendBase:  defaultSendBaseURL,
		retry:     retry.Default,
		userAgent: useragent.Default(),
	}
	for _, o := range opts {
		o(c)
	}
	if !c.allowInsecureBaseURL {
		if isInsecureBaseURL(c.apiBase) {
			return nil, fmt.Errorf("%w: apiBase=%q", ErrInsecureBaseURL, redact.URL(c.apiBase))
		}
		if isInsecureBaseURL(c.sendBase) {
			return nil, fmt.Errorf("%w: sendBase=%q", ErrInsecureBaseURL, redact.URL(c.sendBase))
		}
	}
	if problem := baseurl.Problem(c.apiBase); problem != "" {
		return nil, fmt.Errorf("%w: apiBase: %s", ErrInvalidBaseURL, problem)
	}
	if problem := baseurl.Problem(c.sendBase); problem != "" {
		return nil, fmt.Errorf("%w: sendBase: %s", ErrInvalidBaseURL, problem)
	}
	if c.userAgentErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidUserAgent, c.userAgentErr)
	}

	return c, nil
}

// isInsecureBaseURL reports whether u uses a non-https scheme on a
// non-loopback host. Mirrors monobank.isInsecureBaseURL.
func isInsecureBaseURL(u string) bool {
	parsed, err := url.Parse(u)
	if err != nil || parsed == nil {
		return false
	}
	if parsed.Scheme == "https" || parsed.Scheme == "" {
		return false
	}
	host := parsed.Hostname()
	if strings.ToLower(host) == "localhost" { // EqualFold also takes letters outside ASCII
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

// ByLongID returns the current info for a jar by its long (longJarId
// / extJarId) identifier. You can find this ID in the jar widget URL
// or obtain it from [Client.ByShortID]. An empty or blank ID returns
// [ErrEmptyJarID] without sending a request.
//
// A 429, a 5xx answer (but 501 and 505) and a failure of the network (a refused connection, a
// timeout, an answer that breaks off) are retried by default, up to 3 attempts in total (see
// [WithRetry] for the numbers, and to turn that off). What comes back after
// the last attempt is the error of that attempt. A 404, any other status and
// a 200 that reports an error are returned at once.
//
// A 200 answer with an errCode, an errorCode or an errorDescription, or
// without jarId, amount or currency (null and an empty jarId included), is not
// returned as a jar:
// the error wraps an [*APIError] with StatusCode 200, as it does for a 200 that
// is not JSON. The other fields may
// be missing and are then empty, and so are those of another JSON type; see
// [Info.HasClosed].
//
// One of these is an error even if the body also has jar fields. A number is a
// code like a string, 0 included. With the code TMR the error is
// [ErrRateLimited]. A true, or an object or an array with a value in it, is an
// error too, but no code can be read from it: ErrCode of the [*APIError] is
// empty, and the error is neither [ErrRateLimited] nor [ErrNotFound]. null, a
// blank string, false, and an object or an array of nothing but these are no
// error.
func (c *Client) ByLongID(ctx context.Context, longJarID string) (*Info, error) {
	if pathid.Invalid(longJarID) {
		return nil, ErrEmptyJarID
	}
	if err := reqtext.String(longJarID, "longJarID", "jar", nil); err != nil {
		return nil, err
	}
	var info *Info
	var call notsent.Call
	var seen undocopt.Answer
	defer seen.Done()
	n := 0
	err := c.retry.Run(ctx, func() (err error) {
		n++
		info, err = c.byLongID(ctx, &call, &seen, n, longJarID)

		return err
	})
	if err != nil {
		return nil, call.End(err)
	}

	return info, nil
}

// byLongID is one attempt of [Client.ByLongID]. It returns a
// [*retry.Transient] for the failures worth another attempt, and the
// bank's answer as it is for the rest.
func (c *Client) byLongID(
	ctx context.Context, call *notsent.Call, seen *undocopt.Answer, attempt int, longJarID string,
) (*Info, error) {
	u := c.apiBase + longIDPath(longJarID)
	safeURL := redact.URL(c.apiBase) + "/bank/jar/***"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("jar: build request: %w", scrubURL(err, u, safeURL, longJarID))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := call.Do(c.h, req)
	if err != nil {
		return nil, networkFailure(ctx, "do request", scrubURL(err, u, safeURL, longJarID))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	// Only a 200 needs its body whole. For any other status the status is
	// the answer, so a body that breaks off must not hide it: a 429 or a
	// 5xx is still retried and still reaches the caller as the bank's
	// answer, as in the shared client.
	if err != nil && resp.StatusCode == http.StatusOK {
		return nil, networkFailure(ctx, "read response body", scrubURL(err, u, safeURL, longJarID))
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, notFound(body)
	}
	body, tooLarge := cutBody(body)
	if resp.StatusCode != http.StatusOK {
		apiErr := decodeAPIError(resp.StatusCode, body)
		if retry.Temporary(resp.StatusCode) {
			return nil, &retry.Transient{RetryAfter: retry.ParseHint(resp.Header), Cause: apiErr}
		}

		return nil, apiErr
	}
	if tooLarge != nil {
		return nil, tooLarge
	}
	if err := errCodeIn200(body); err != nil {
		return nil, err
	}
	c.answered(seen, resp, http.MethodGet, longIDPath(longJarID), nil, attempt)
	out, err := decodeInfo(body)
	seen.Decoded(new(infoAnswer), jsonfield.WithoutMark(body), err)
	if err != nil {
		return nil, undecoded(err, body)
	}
	if err := requireJarField(body, "jarId", "amount", "goal", "title", "ownerName", "currency"); err != nil {
		return nil, seen.Missing("jarId", err)
	}
	if missing := missingInfoField(out, body); missing != "" {
		return nil, seen.Missing(missing, fmt.Errorf("jar: response has no %s: %w", missing, decodeAPIError(http.StatusOK, body)))
	}
	return &out, nil
}

// optional is a field the caller can do without: a value of another JSON
// type leaves V at its zero value and is not an error. OK reports that V was
// read; null is not.
type optional[T any] struct {
	V  T
	OK bool
}

func (o *optional[T]) UnmarshalJSON(data []byte) error {
	var v *T
	*o = optional[T]{}
	if json.Unmarshal(data, &v) == nil && v != nil {
		o.V, o.OK = *v, true
	}

	return nil
}

type rawInfo Info

// infoAnswer is what [decodeInfo] reads.
type infoAnswer struct {
	rawInfo
	Currency    ccy.Code         `json:"currency"`
	Title       optional[string] `json:"title"`
	OwnerName   optional[string] `json:"ownerName"`
	OwnerIcon   optional[string] `json:"ownerIcon"`
	Goal        optional[int64]  `json:"goal"`
	Description optional[string] `json:"description"`
	Closed      optional[bool]   `json:"closed"`
}

// decodeInfo reads the answer of [Client.ByLongID]. It is not a method of
// Info: one would also decode a caller's struct that embeds Info, and leave
// the other fields of that struct empty.
func decodeInfo(body []byte) (Info, error) {
	var aux infoAnswer
	if err := lenient.Unmarshal(jsonfield.WithoutMark(body), &aux); err != nil {
		return Info{}, err
	}
	out := Info(aux.rawInfo)
	out.Currency = int(aux.Currency)
	out.Title, out.OwnerName, out.OwnerIcon = aux.Title.V, aux.OwnerName.V, aux.OwnerIcon.V
	out.Goal, out.Description = aux.Goal.V, aux.Description.V
	out.Closed, out.HasClosed = aux.Closed.V, aux.Closed.OK

	return out, nil
}

// missingInfoField names the first field that body, decoded into info,
// lacks of those a jar cannot do without; it is empty when all are there.
// An empty jarId and a currency of 0, which ISO 4217 does not have, count
// as missing. An amount of 0 is a value.
func missingInfoField(info Info, body []byte) string {
	var probe struct {
		Amount *int64 `json:"amount"`
	}
	_ = json.Unmarshal(jsonfield.WithoutMark(body), &probe) // decoded into Info without an error before
	switch {
	case strings.TrimSpace(info.JarID) == "":
		return "jarId"
	case probe.Amount == nil:
		return "amount"
	case info.Currency == 0:
		return "currency"
	}

	return ""
}

// jarShortIDMode is the value of the "Pc" field expected by
// send.monobank.ua/api/handler. Mono treats it as a request-flow
// marker; "random" comes from the bank's own client-side code and
// is the only value confirmed to work in production.
const jarShortIDMode = "random"

// shortIDRequest is the body of POST to send.monobank.ua/api/handler.
type shortIDRequest struct {
	C        string `json:"c"`
	ClientID string `json:"clientId"`
	Pc       string `json:"Pc"`
}

// ByShortID looks up jar info by the short clientId, the id in the share
// link https://send.monobank.ua/jar/{clientId}; [ParseShareLink] takes it
// out of a link. An empty or blank id returns [ErrEmptyClientID] and one
// that is not ASCII letters and digits [ErrInvalidClientID], without
// sending a request. This call goes to send.monobank.ua, whose limits are
// stricter — cache the result.
//
// Useful for a one-off lookup of longJarId from a short link. For
// regular balance refreshes use [Client.ByLongID].
//
// The lookup is a POST. The bank does not document this endpoint. As far
// as the SDK has seen it only looks a jar up, so the SDK treats it as safe
// to repeat, and it may be sent more than once. A 429, a 5xx answer (but 501 and 505) and a
// failure of the network are retried by default, up to 3 attempts in total,
// exactly as in [Client.ByLongID] (see [WithRetry] for the numbers, and to
// turn that off). A 429 can cost up to two more requests to this host, which
// has stricter limits; WithRetry(1, 0, 0) switches that off. What comes back
// after the last attempt is the error of that attempt. A 404, any other
// status and a 200 that reports an error are returned at once.
//
// A 200 answer with an errCode, an errorCode or an errorDescription, or
// without any of extJarId, longJarId, jarAmount and jarGoal, is not returned as
// a jar, nor is one with a blank extJarId or longJarId and no other id: the
// error wraps an [*APIError] with StatusCode 200, as it does for a 200 that is
// not JSON. An answer with one of those
// fields but no jarAmount is returned with [SendInfo.HasJarAmount] false.
// Another field that could not be read is zero, see [SendInfo].
//
// One of these is an error even if the body also has jar fields. A number is a
// code like a string, 0 included. With the code TMR the error is
// [ErrRateLimited]. A true, or an object or an array with a value in it, is an
// error too, but no code can be read from it: ErrCode of the [*APIError] is
// empty, and the error is neither [ErrRateLimited] nor [ErrNotFound]. null, a
// blank string, false, and an object or an array of nothing but these are no
// error.
//
// A clientId with no jar currently comes back with ErrCode "7014", not as
// [ErrNotFound]: the bank words 7014 as a temporary error ("try again
// later"), so it cannot be told from a real failure.
func (c *Client) ByShortID(ctx context.Context, clientID string) (*SendInfo, error) {
	if strings.TrimSpace(clientID) == "" {
		return nil, ErrEmptyClientID
	}
	if !isShareID(clientID) {
		return nil, ErrInvalidClientID
	}
	body, err := reqtext.Marshal(shortIDRequest{C: "hello", ClientID: clientID, Pc: jarShortIDMode}, "jar", ErrInvalidClientID)
	if err != nil {
		return nil, err
	}
	var info *SendInfo
	var call notsent.Call
	var seen undocopt.Answer
	defer seen.Done()
	n := 0
	err = c.retry.Run(ctx, func() (err error) {
		n++
		info, err = c.byShortID(ctx, &call, &seen, n, body)

		return err
	})
	if err != nil {
		return nil, call.End(err)
	}

	return info, nil
}

// byShortID is one attempt of [Client.ByShortID]. It builds the request
// and its body reader anew: a reader that an earlier attempt consumed
// would send an empty body. It returns a [*retry.Transient] for the failures
// worth another attempt, and the bank's answer as it is for the rest.
func (c *Client) byShortID(
	ctx context.Context, call *notsent.Call, seen *undocopt.Answer, attempt int, body []byte,
) (*SendInfo, error) {
	u := c.sendBase + shortIDPath
	safeURL := redact.URL(c.sendBase) + shortIDPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("jar: build request: %w", scrubURL(err, u, safeURL))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Content-Type", "application/json")
	resp, err := call.Do(c.h, req)
	if err != nil {
		return nil, networkFailure(ctx, "do request", scrubURL(err, u, safeURL))
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	// As in byLongID: only a 200 needs its body whole, and for any other
	// status a body that breaks off must not hide the status.
	if err != nil && resp.StatusCode == http.StatusOK {
		return nil, networkFailure(ctx, "read response body", scrubURL(err, u, safeURL))
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, notFound(respBody)
	}
	respBody, tooLarge := cutBody(respBody)
	if resp.StatusCode != http.StatusOK {
		apiErr := decodeAPIError(resp.StatusCode, respBody)
		if retry.Temporary(resp.StatusCode) {
			return nil, &retry.Transient{RetryAfter: retry.ParseHint(resp.Header), Cause: apiErr}
		}

		return nil, apiErr
	}
	if tooLarge != nil {
		return nil, tooLarge
	}
	if err := errCodeIn200(respBody); err != nil {
		return nil, err
	}
	// Not into a SendInfo: an error names the field by the type it is read into.
	var answer sendAnswer
	c.answered(seen, resp, http.MethodPost, shortIDPath, body, attempt)
	err = lenient.Unmarshal(jsonfield.WithoutMark(respBody), &answer)
	seen.Decoded(&answer, jsonfield.WithoutMark(respBody), err)
	if err != nil {
		return nil, undecoded(err, respBody)
	}
	if err := requireJarField(respBody, "extJarId", "longJarId", "jarAmount", "jarGoal"); err != nil {
		return nil, seen.Missing("extJarId", err)
	}
	out := answer.sendInfo()
	if out.LongJarID == "" && requireJarField(respBody, "extJarId", "longJarId") == nil { // one came, and it is blank
		return nil, seen.Missing("extJarId", fmt.Errorf("jar: response has no extJarId: %w", parseAPIError(http.StatusOK, respBody)))
	}
	seen.Currencies(ccy.OutsideOrText, "currency") // it sends the code as text

	return &out, nil
}

// notFound is the error of a 404.
func notFound(body []byte) error {
	body, _ = cutBody(body)

	return fmt.Errorf("%w: %w", ErrNotFound, parseAPIError(http.StatusNotFound, body))
}

// cutBody returns body up to [MaxResponseBytes], and the error of a 200 whose
// body is longer.
func cutBody(body []byte) ([]byte, error) {
	if len(body) <= MaxResponseBytes {
		return body, nil
	}
	body = body[:MaxResponseBytes]

	return body, fmt.Errorf("jar: %w: more than %d bytes: %w",
		monobank.ErrResponseTooLarge, MaxResponseBytes, parseAPIError(http.StatusOK, body))
}

// undecoded is the error of a 200 whose body is not the JSON of the endpoint.
func undecoded(err error, body []byte) error {
	return fmt.Errorf("jar: decode response: %w: %w", err, parseAPIError(http.StatusOK, body))
}

// errCodeIn200 returns the failure a 200 body reports, if it reports
// one: send.monobank.ua does that. An errCode, an errorCode or an
// errorDescription marks it by the rule of every package, see
// [lenient.Failure]: errText may be absent, and a success may carry
// "errCode": "" or null. A number is a code like a string: 7014 is the code
// "7014". The probe reads nothing else, so that an errText of an unexpected
// type cannot turn the failure into a success.
//
// A field that is neither a string nor a number (true, or an object or an array
// with a value, in the last occurrence of the key) is a failure too, with an
// unreadable code: it comes back as an [*APIError] with an empty ErrCode,
// wrapped in a plain error as for the other 200s of an unexpected shape (see
// [requireJarField]). It is neither [ErrRateLimited] nor [ErrNotFound]: both are
// told by the code, which here is unknown. The raw value is only in Body; the
// error text never has it.
func errCodeIn200(body []byte) error {
	said := lenient.ReadFailure(jsonfield.WithoutMark(body))
	switch {
	case said == lenient.Failure{}:
		return nil
	case said.Code() == "" && said.ErrorDescription.Text == "":
		return fmt.Errorf("jar: %s is neither a string nor a number: %w", said, parseAPIError(http.StatusOK, body))
	default:
		return decodeAPIError(http.StatusOK, body)
	}
}

// requireJarField returns an error when body, already decoded without
// one, has none of fields or has them only as null, or a jarGoal that is not a
// number. Such a body ({},
// null, a failure of another shape) would otherwise come out as a jar
// with nothing collected. One field is enough: the endpoints are
// undocumented, so the body is not held to a schema.
func requireJarField(body []byte, fields ...string) error {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(jsonfield.WithoutMark(body), &obj)
	for key, v := range obj {
		// EqualFold, as encoding/json matched the keys when decoding.
		isField := func(f string) bool { return strings.EqualFold(f, key) }
		if strings.EqualFold(key, "jarGoal") && json.Unmarshal(v, new(int64)) != nil {
			continue // it was left out of the result
		}
		if string(v) != "null" && slices.ContainsFunc(fields, isField) {
			return nil
		}
	}

	return fmt.Errorf("jar: response has no jar fields: %w", decodeAPIError(http.StatusOK, body))
}

// decodeAPIError builds an [APIError] from a non-success response. A
// body that is not JSON (or JSON of an unknown shape) still yields an
// APIError carrying the status and the raw body.
func decodeAPIError(status int, body []byte) error {
	e := parseAPIError(status, body)
	if isRateLimited(e) {
		return fmt.Errorf("%w: %w", ErrRateLimited, e)
	}
	return notFoundOr(e)
}

// parseAPIError fills an [APIError] from whatever fields body has. The
// code is read by [lenient.ReadFailure], so a number keeps the text it was
// written with, and a repeated key gives the code of its last
// occurrence that is filled.
func parseAPIError(status int, body []byte) *APIError {
	var e APIError
	_ = json.Unmarshal(jsonfield.WithoutMark(body), &e) // best effort; Body keeps the original
	said := lenient.ReadFailure(jsonfield.WithoutMark(body))
	e.ErrCode, e.ErrorDescription = banktext.Code(said.Code()), said.ErrorDescription.Text
	e.StatusCode = status
	e.Body = body

	return &e
}
