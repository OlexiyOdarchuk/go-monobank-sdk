package corporate

import (
	"bytes"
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
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// ErrInsecureCallback is returned by [Client.Auth] when the
// callbackURL points at a non-loopback host over an http:// scheme.
// Once the client approves access, Mono calls that URL with a GET
// request carrying your requestID in the X-Request-Id header — over
// plain http, anyone on the path can read it and impersonate your
// service. Override with [Client.AllowInsecureCallback] when you
// really need an http callback (debugging through a proxy).
var ErrInsecureCallback = errors.New("corporate: X-Callback must be https for non-loopback hosts")

// ErrInvalidCallback is returned by [Client.Auth] when a non-empty
// callbackURL fails to parse or is not an absolute http(s) URL with a
// host. An empty callbackURL is valid: it means "no callback, I will
// poll".
var ErrInvalidCallback = errors.New("corporate: X-Callback is unparseable")

// ErrInvalidPermissions is returned by [Client.Auth] and
// [Client.AuthWithOptions] for an empty permission, and for a permission
// set the bank is documented to refuse with 400: "i" together with other
// letters, "j" without [AuthOptions.SendIDs] (Auth sends none), or
// SendIDs with permissions that do not include "j".
var ErrInvalidPermissions = errors.New("corporate: invalid X-Permissions")

// TokenRequest is the response from POST /personal/auth/request.
// RequestID is the short-lived access-request identifier; AcceptURL
// is the link to redirect the client to (or embed in a QR code) so
// they can approve access in the Mono mobile app.
type TokenRequest struct {
	RequestID string `json:"tokenRequestId"`
	AcceptURL string `json:"acceptUrl"`
}

// LogValue implements [slog.LogValuer]. The request identifier is
// hidden and the link keeps only its scheme and host (only the scheme,
// if it is not a web address). The JSON is the wire format and is not
// masked.
func (t TokenRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("requestId", redact.Secret(t.RequestID)),
		slog.String("acceptUrl", redact.URL(t.AcceptURL)),
	)
}

// Format prints, for every verb, the masked view that
// [TokenRequest.LogValue] gives slog.
func (t TokenRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, t.LogValue()) }

const urlPathAuth = "/personal/auth/request"

// AllowInsecureCallback toggles the opt-out for the X-Callback
// scheme guard in [Client.Auth]. Call it once during setup if you
// really need an http callback (debugging via a recorded proxy).
//
//	cli.AllowInsecureCallback(true)
//	tok, err := cli.Auth(ctx, "http://debug.internal/cb", auth.PermSt)
func (c *Client) AllowInsecureCallback(allow bool) {
	c.allowInsecureCallback = allow
}

// Auth initiates a request for access to a client's data.
//
// callbackURL is optional. When set, it is sent in X-Callback and,
// per the spec, Mono calls it "after the client approves access (GET
// request with the X-Request-Id header)". When empty, no X-Callback
// header is sent and you learn about the approval by polling
// [Client.CheckAuth].
//
// permissions are sent in the X-Permissions header, one letter per
// permission (see [auth.Permission]). A letter given twice is sent once.
// "i" together with other letters, and "j" ([auth.PermJar]), return
// [ErrInvalidPermissions] without a request: the bank refuses the first,
// and the second needs sendIds in the body, which Auth does not send.
// Request "j" with [Client.AuthWithOptions].
//
// To request every permission the company has, pass no permissions at
// all: no header is sent, which the bank reads that way. A list without
// elements passed as permissions... is the same call. An empty or blank
// permission, alone or among others, is not: it returns
// [ErrInvalidPermissions] without a request, because a value that was
// left unset must not ask for everything.
//
// SECURITY: a non-empty callbackURL must be https on non-loopback
// hosts. Over plain http the requestID Mono sends in the callback can
// be captured and replayed against the bank to mimic your service.
// Override deliberately via [Client.AllowInsecureCallback] for
// debugging through a recorded proxy.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/post
//
//monobank:endpoint POST /personal/auth/request
func (c *Client) Auth(ctx context.Context, callbackURL string, permissions ...auth.Permission) (*TokenRequest, error) {
	return c.AuthWithOptions(ctx, callbackURL, AuthOptions{}, permissions...)
}

// AuthOptions configures POST /personal/auth/request. The zero value
// sends the same request as [Client.Auth].
type AuthOptions struct {
	// SendIDs are the sendId values of the client's jars that access
	// is requested to, sent as sendIds. A sendId is the part of the
	// jar link https://send.monobank.ua/jar/XXXXXXXXXX after the host,
	// "jar/XXXXXXXXXX"; the client has to give it to you. The spec
	// makes sendIds required for permission "j" and allowed only with
	// it; the jars must belong to one client. A value given twice is
	// sent once. The SDK does not check the format: the bank answers a
	// malformed or unknown sendId with 400.
	SendIDs []string

	// DisableDeeplink sends X-Use-Deeplink: false so the client is
	// not redirected to the company's app after granting or denying
	// access. By default the header is omitted.
	DisableDeeplink bool
}

// authBody is the JSON body of POST /personal/auth/request.
type authBody struct {
	SendIDs []string `json:"sendIds"`
}

// AuthWithOptions is [Client.Auth] with control over the return link
// and an optional request body. Use
// it to request permission "j" ([auth.PermJar], jars), which needs
// [AuthOptions.SendIDs]:
//
//	tok, err := cli.AuthWithOptions(ctx, "", corporate.AuthOptions{
//		SendIDs: []string{"jar/9FbwRMoYJt"},
//	}, auth.PermJar)
//
// The body is not signed: X-Sign covers X-Time, X-Permissions and the
// path, as for Auth. With empty opts no body is sent and the call is
// the same as Auth. Besides the errors of Auth, it returns
// [ErrInvalidPermissions] without a request when "j" is among the
// permissions and SendIDs is empty, or when SendIDs is set and the
// permissions, given explicitly, do not include "j". With no
// permissions the bank requests all of the company's, so SendIDs is
// sent as is and the bank decides.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/post
//
//monobank:endpoint POST /personal/auth/request
func (c *Client) AuthWithOptions(
	ctx context.Context, callbackURL string, opts AuthOptions, permissions ...auth.Permission,
) (*TokenRequest, error) {
	if err := validateCallbackURL(callbackURL, c.allowInsecureCallback); err != nil {
		return nil, err
	}
	sendIDs := dedup(opts.SendIDs)
	permissions, err := permissionLetters(permissions, len(sendIDs) > 0)
	if err != nil {
		return nil, err
	}
	body := io.Reader(http.NoBody)
	if len(sendIDs) > 0 {
		b, merr := json.Marshal(authBody{SendIDs: sendIDs})
		if merr != nil {
			return nil, fmt.Errorf("marshal: %w", merr)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlPathAuth, body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if callbackURL != "" {
		req.Header.Set("X-Callback", callbackURL)
	}

	if opts.DisableDeeplink {
		req.Header.Set("X-Use-Deeplink", "false")
	}

	var out TokenRequest
	if err := c.do(req, c.authMaker.NewPermissions(permissions...), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// dedup drops repeats, keeping the first of each; the bank answers a
// repeated sendId with 400 "duplicate sendId values".
func dedup(values []string) []string {
	var out []string
	for _, v := range values {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}

	return out
}

// permissionLetters splits permissions into single letters, drops
// repeats (the bank answers them with 400 "Duplicate values in
// 'X-Permissions'") and refuses the sets the bank is documented to
// refuse. It also refuses an empty element, which would drop out here and
// could leave no header at all, that is, a request for every permission;
// a blank one counts as empty because HTTP trims header values.
// withSendIDs says whether the request carries sendIds, which
// "j" needs and which need "j". Letters it does not know pass through:
// the bank may add more.
func permissionLetters(permissions []auth.Permission, withSendIDs bool) ([]auth.Permission, error) {
	var letters []auth.Permission
	for i, p := range permissions {
		if strings.TrimSpace(string(p)) == "" {
			return nil, fmt.Errorf("%w: permission %d of %d is empty", ErrInvalidPermissions, i+1, len(permissions))
		}
		for _, l := range string(p) {
			if !slices.Contains(letters, auth.Permission(l)) {
				letters = append(letters, auth.Permission(l))
			}
		}
	}
	jar := slices.Contains(letters, "j")
	if jar && !withSendIDs {
		return nil, fmt.Errorf("%w: \"j\" needs sendIds (AuthOptions.SendIDs)", ErrInvalidPermissions)
	}
	if withSendIDs && len(letters) > 0 && !jar {
		return nil, fmt.Errorf("%w: sendIds need permission \"j\"", ErrInvalidPermissions)
	}
	if len(letters) > 1 && slices.Contains(letters, "i") {
		return nil, fmt.Errorf("%w: \"i\" cannot be combined with other permissions", ErrInvalidPermissions)
	}

	return letters, nil
}

// validateCallbackURL accepts an empty URL (no callback), refuses
// anything but an absolute http(s) URL with a host, and http:// on
// non-loopback hosts unless explicitly allowed. Mirrors the loopback
// definition used by [monobank.WithBaseURL].
func validateCallbackURL(callbackURL string, allowInsecure bool) error {
	if callbackURL == "" {
		return nil
	}
	u, err := url.Parse(callbackURL)
	// "https:host" and "https://" parse without a host; the bank has
	// nowhere to send the GET.
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ErrInvalidCallback
	}
	if u.Scheme == "https" {
		return nil
	}
	if allowInsecure {
		return nil
	}
	host := u.Hostname()
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return ErrInsecureCallback
}

// CheckAuth checks the status of an access request by requestID. It
// returns nil when the client has approved access. Otherwise it
// returns a [monobank.APIError]. A 401 says why access is not given,
// see [AuthReasonOf]: only [AuthReasonPending] means keep polling
// ([IsAuthPending]); the bank sends no notice when the client declines,
// so [AuthReasonRejected] here is the only sign of it. A 404 "Request
// not found" means the request is unknown or was not approved within
// 24 hours. Polling every 3-5 seconds is a typical strategy.
//
// CheckAuth ignores the body of the 200; [Client.CheckAuthStatus]
// returns it.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/get
//
//monobank:endpoint GET /personal/auth/request
func (c *Client) CheckAuth(ctx context.Context, requestID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlPathAuth, http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.do(req, c.authMaker.New(requestID), nil, http.StatusOK)
}

// ProlongStatus is the state of the bank's offer to the client to
// prolong access. A string type: the bank may add values.
type ProlongStatus string

// ProlongWaitDecision means the client has been offered to prolong the
// access and has not answered yet.
const ProlongWaitDecision ProlongStatus = "waitDecision"

// AccessStatus is the body of a 200 from GET /personal/auth/request:
// access is granted.
type AccessStatus struct {
	// ValidUntil is when the access ends; zero for access without an
	// end, for which the bank returns an empty object. Granted access
	// lasts 90 days, and a day before the end the client is offered to
	// prolong it.
	ValidUntil time.Time `json:"validUntil,omitzero"`
	// ProlongStatus is [ProlongWaitDecision] while the client has not
	// answered the offer to prolong; empty otherwise.
	ProlongStatus ProlongStatus `json:"prolongStatus,omitempty"`
}

// ErrAccessStatusUnreadable is returned by [Client.CheckAuthStatus]
// when the bank answered 200, so access is granted, but the body could
// not be decoded. The status returned with it is the zero value.
var ErrAccessStatusUnreadable = errors.New("corporate: access is granted, but its status could not be read")

// CheckAuthStatus is [Client.CheckAuth] that also returns the body of
// the 200: until when the access is valid and whether the client has
// been offered to prolong it. Errors are the same as for CheckAuth,
// with one more: if the 200 body cannot be decoded, CheckAuthStatus
// returns a zero [AccessStatus] together with an error that matches
// [ErrAccessStatusUnreadable], because access is granted all the same.
// An empty body is not an error: CheckAuth takes any 200 as granted.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/get
//
//monobank:endpoint GET /personal/auth/request
func (c *Client) CheckAuthStatus(ctx context.Context, requestID string) (*AccessStatus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlPathAuth, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	// The body is read raw so that a 200 that does not decode can be
	// told apart from a request the bank refused.
	var body []byte
	if err := c.do(req, c.authMaker.New(requestID), &body, http.StatusOK); err != nil {
		return nil, err
	}
	var out AccessStatus
	if len(bytes.TrimSpace(body)) == 0 {
		return &out, nil
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return &AccessStatus{}, fmt.Errorf("%w: %w", ErrAccessStatusUnreadable, err)
	}

	return &out, nil
}

// AuthReason is the errorDescription of a 401 the bank returns for a
// request-id from [Client.CheckAuth], [Client.ClientInfo] and
// [Client.Transactions]. A string type: an undocumented description
// comes back as it is.
type AuthReason string

// The 401 descriptions in the corporate spec (v261113).
const (
	// AuthReasonPending: the client has not approved the request yet.
	// Keep polling; an unapproved request is deleted after 24 hours.
	AuthReasonPending AuthReason = "X-Request-Id unauthorized"
	// AuthReasonRejected: the client declined or revoked access, or a
	// newer approval with the same permissions closed this request.
	// Create a new request.
	AuthReasonRejected AuthReason = "X-Request-Id rejected"
	// AuthReasonExpired: the request expired. Create a new one.
	AuthReasonExpired AuthReason = "X-Request-Id expired"
	// AuthReasonAccessPeriodExpired: the 90 days of granted access are
	// over. Create a new request.
	AuthReasonAccessPeriodExpired AuthReason = "X-Request-Id access period expired"
	// AuthReasonPermissionDenied: the statement of this account needs a
	// permission the access does not have ("s", "f" or "j", by account
	// type). Only [Client.Transactions] returns it.
	AuthReasonPermissionDenied AuthReason = "Permission denied"
)

// legacyAuthPending is how an earlier spec worded
// [AuthReasonPending]. It is still taken as pending, in case the bank
// answers with it: polling should not stop on a change of wording.
const legacyAuthPending = "Request is unauthorized yet"

// AuthReasonOf returns the reason of a 401 in err, or "" if err holds
// no [monobank.APIError] with status 401.
func AuthReasonOf(err error) AuthReason {
	var apiErr *monobank.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
		return ""
	}

	return AuthReason(strings.TrimSpace(apiErr.ErrorDescription))
}

// IsAuthPending reports whether err from [Client.CheckAuth] means the
// client has not approved the access request yet: a 401 with
// [AuthReasonPending]. Any other 401 (rejected, expired, access period
// over, or a description the spec does not list), 404, 403 and
// transport failures are not pending, so a polling loop stops on them.
func IsAuthPending(err error) bool {
	r := AuthReasonOf(err)

	return strings.EqualFold(string(r), string(AuthReasonPending)) || strings.EqualFold(string(r), legacyAuthPending)
}
