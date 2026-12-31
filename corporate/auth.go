package corporate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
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
// callbackURL fails to parse, is not an absolute http(s) URL with a
// host, or contains whitespace, userinfo, a fragment, characters outside
// ASCII or a port that cannot be, or may be read as another address (see
// [Client.SetWebHook]). The error text does not contain the address. An
// empty callbackURL is valid: it means "no callback, I will poll".
var ErrInvalidCallback = errors.New("corporate: invalid X-Callback")

// ErrInvalidPermissions is returned by [Client.Auth] and
// [Client.AuthWithOptions] for an empty permission, for one with anything
// but ASCII letters, and for a permission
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

// AllowInsecureCallback lets an http callback address on a non-loopback host
// through: X-Callback of [Client.Auth] and
// [SignatureCreateRequest.CallbackURL] of [Client.SignatureCreate]. It is for
// tests and debugging only, for example through a recorded proxy; the other
// checks of the address stay. Call it once during setup.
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
//
// The request is sent once, also with monobank.WithUnsafeRetries: a repeat
// would make a second access request. An answer that cannot be read, or has
// no tokenRequestId or acceptUrl, is an error that says that the
// request may have been created; it is of no use without them, so create a
// new one. The bank deletes an unapproved request after 24 hours.
//
// An answer with an errCode, an errorCode or an errorDescription that is not
// blank is an error. If it has the tokenRequestId too, the result comes
// with the error: something may have been created.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/post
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
	// sent once. One that is not of that form is [ErrInvalidSendID]; the
	// bank answers an unknown one with 400.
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
//
// An answer with an errCode, an errorCode or an errorDescription that is not
// blank is an error. If it has the tokenRequestId too, the result comes
// with the error: something may have been created.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/post
func (c *Client) AuthWithOptions(
	ctx context.Context, callbackURL string, opts AuthOptions, permissions ...auth.Permission,
) (*TokenRequest, error) {
	if err := validateCallbackURL(callbackURL, c.allowInsecureCallback); err != nil {
		return nil, err
	}
	sendIDs := dedup(opts.SendIDs)
	if err := checkSendIDs(sendIDs); err != nil {
		return nil, err
	}
	permissions, err := permissionLetters(permissions, len(sendIDs) > 0)
	if err != nil {
		return nil, err
	}
	body := io.Reader(http.NoBody)
	if len(sendIDs) > 0 {
		b, merr := reqtext.Marshal(authBody{SendIDs: sendIDs}, "corporate", ErrInvalidSendID)
		if merr != nil {
			return nil, merr
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, urlPathAuth, body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if callbackURL != "" {
		req.Header.Set("X-Callback", callbackURL)
	}

	if opts.DisableDeeplink {
		req.Header.Set("X-Use-Deeplink", "false")
	}

	const what = "the access request"
	var out TokenRequest
	seen, err := c.create(req, c.authMaker.NewPermissions(permissions...), what, &out)
	defer seen.Done()
	if err != nil {
		if nofield.Beside(err, &out) && strings.TrimSpace(out.RequestID) != "" {
			return &out, err
		}

		return nil, err
	}
	if err := requireField(seen, "tokenRequestId", out.RequestID); err != nil {
		return nil, mayExist(what, err)
	}
	if err := requireField(seen, "acceptUrl", out.AcceptURL); err != nil {
		return nil, mayExist(what, err)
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
		if strings.ContainsFunc(string(p), notLetter) {
			return nil, fmt.Errorf("%w: permission %d of %d has a character that is not a letter", ErrInvalidPermissions, i+1, len(permissions))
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

// notLetter reports whether r is not an ASCII letter, which every permission
// of the spec is.
func notLetter(r rune) bool { return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') }

// validateCallbackURL accepts an empty URL (no callback) and checks another
// like a webhook address. http:// on a non-loopback host is refused unless
// explicitly allowed.
func validateCallbackURL(callbackURL string, allowInsecure bool) error {
	return checkCallback(callbackURL, allowInsecure, ErrInvalidCallback, ErrInsecureCallback)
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
// Only an answer that the spec describes confirms the access: a 200 with an
// empty JSON object or with an object that has validUntil or prolongStatus,
// a null one, which is read as absent, included. Any other body is an error, an
// empty one too, and so is a status answer without any described field. One
// with an errCode, an errorCode or an errorDescription that is not blank is a
// [monobank.APIError], and a repeated key of a field that is read is an error
// too.
//
// CheckAuth judges the answer as [Client.CheckAuthStatus] does and returns the
// same errors, [ErrAccessStatusUnreadable] included: a status answer whose
// fields could not be read is an error.
//
// An empty or blank requestID, and one with spaces at its ends or a control
// character, is [ErrEmptyID], and nothing is sent.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/get
func (c *Client) CheckAuth(ctx context.Context, requestID string) error {
	_, err := c.CheckAuthStatus(ctx, requestID)

	return err
}

// accessStatus asks for the state of the access. A nil err means that the
// answer confirms it; unreadable is then the error of a field of the answer.
func (c *Client) accessStatus(ctx context.Context, seen *undocopt.Answer, requestID string) (out AccessStatus, unreadable, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlPathAuth, http.NoBody)
	if err != nil {
		return out, nil, fmt.Errorf("create request: %w", err)
	}
	var body []byte
	if err := c.do(req, c.authMaker.New(requestID), &body, http.StatusOK); err != nil {
		return out, nil, err
	}
	body = jsonfield.WithoutMark(body)
	const unconfirmed = "corporate: the answer does not confirm the access: %w"
	if len(bytes.TrimSpace(body)) == 0 {
		return out, nil, fmt.Errorf(unconfirmed, monobank.ErrEmptyResponse)
	}
	var object map[string]json.RawMessage
	if err = jsonfield.Unmarshal(body, &object); err == nil && object == nil {
		err = jsonfield.Unusable(errors.New("it is null"))
	}
	if err != nil {
		seen.Decoded(&out, body, err)

		return out, nil, fmt.Errorf(unconfirmed, err)
	}
	if err := lenient.Repeated(body, &out); err != nil {
		return out, nil, fmt.Errorf(unconfirmed, err)
	}
	out, described, unreadable := readAccessStatus(body)
	if errors.Is(unreadable, errNoEnd) {
		seen.Decoded(&out, body, nil)

		return out, seen.Missing("validUntil", unreadable), nil
	}
	seen.Decoded(&out, body, unreadable)
	if len(object) > 0 && !described {
		return AccessStatus{}, nil, fmt.Errorf(unconfirmed,
			seen.Missing("validUntil", nofield.Error("it has neither validUntil nor prolongStatus")))
	}

	return out, unreadable, nil
}

// ProlongStatus is the state of the bank's offer to the client to
// prolong access. A string type: the bank may add values.
type ProlongStatus string

// ProlongWaitDecision means the client has been offered to prolong the
// access and has not answered yet.
const ProlongWaitDecision ProlongStatus = "waitDecision"

// AccessStatus is the body of a 200 from GET /personal/auth/request.
type AccessStatus struct {
	// ValidUntil is when the access ends. It is zero when the answer has no
	// validUntil, or null in its place: the bank returns an empty object for
	// access without an end. When a [ProlongStatus] comes without a
	// ValidUntil, or validUntil is not a date, the zero time comes with
	// [ErrAccessStatusUnreadable] and does not mean access without an end.
	//
	// A time in the past is returned as it is: compare it with the current
	// time. Granted access lasts 90 days, and a day before the end the client
	// is offered to prolong it.
	ValidUntil time.Time `json:"validUntil,omitzero"`
	// ProlongStatus is [ProlongWaitDecision] while the client has not
	// answered the offer to prolong; empty otherwise.
	ProlongStatus ProlongStatus `json:"prolongStatus,omitempty"`
}

// ErrAccessStatusUnreadable is returned by [Client.CheckAuth] and
// [Client.CheckAuthStatus] when the bank answered 200 with a status whose
// fields could not be read: a validUntil or a prolongStatus of another form, or
// a prolongStatus without a readable validUntil. The status that
// CheckAuthStatus returns with it holds what could be read; do not take its
// zero ValidUntil for access without an end. A caller that only needs to know
// that the bank answered 200 can test for it with errors.Is.
var ErrAccessStatusUnreadable = errors.New("corporate: the bank answered 200, but the access status could not be read")

// CheckAuthStatus is [Client.CheckAuth] that also returns the body of
// the 200: until when the access is valid and whether the client has
// been offered to prolong it. Errors are the same as for CheckAuth. With
// [ErrAccessStatusUnreadable] the [AccessStatus] holds what could be read. For
// access without an end the bank returns an empty object; a null validUntil is
// read as an absent one, and a prolongStatus beside an absent validUntil is
// [ErrAccessStatusUnreadable].
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1auth~1request/get
func (c *Client) CheckAuthStatus(ctx context.Context, requestID string) (*AccessStatus, error) {
	if err := checkRequestID(requestID); err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	out, unreadable, err := c.accessStatus(ctx, seen, requestID)
	if err != nil {
		return nil, err
	}
	if unreadable != nil {
		return &out, fmt.Errorf("%w: %w", ErrAccessStatusUnreadable, unreadable)
	}

	return &out, nil
}

// errNoEnd is the error of an offer to prolong an access that has no end.
var errNoEnd = jsonfield.Unusable(errors.New("prolongStatus came without validUntil"))

// readAccessStatus reads the fields of the object one by one, so that one that
// cannot be read does not take the other with it. described says that the
// object has one of them.
func readAccessStatus(body []byte) (out AccessStatus, described bool, err error) {
	var sent struct {
		ValidUntil    json.RawMessage `json:"validUntil"`
		ProlongStatus json.RawMessage `json:"prolongStatus"`
	}
	if err := jsonfield.Unmarshal(body, &sent); err != nil {
		return out, false, err
	}
	described = len(sent.ValidUntil) > 0 || len(sent.ProlongStatus) > 0
	var problems []error
	if len(sent.ProlongStatus) > 0 {
		if err := jsonfield.Unmarshal(sent.ProlongStatus, &out.ProlongStatus); err != nil {
			problems = append(problems, fmt.Errorf("prolongStatus: %w", err))
		}
	}
	if len(sent.ValidUntil) > 0 && string(sent.ValidUntil) != "null" {
		var at time.Time
		if json.Unmarshal(sent.ValidUntil, &at) != nil || at.IsZero() {
			// The zero time stands for an access without an end.
			problems = append(problems, jsonfield.Unusable(errors.New("validUntil is not a date")))
		} else {
			out.ValidUntil = at
		}
	}

	if len(problems) == 0 && out.ValidUntil.IsZero() && len(sent.ProlongStatus) > 0 && string(sent.ProlongStatus) != "null" {
		problems = append(problems, errNoEnd)
	}

	return out, described, errors.Join(problems...)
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
	// over. Stop the requests for this client and create a new request for
	// access. The SDK does not repeat a request after this answer. To see
	// the end in advance, watch [AccessStatus.ValidUntil] or
	// [GrantInfo.ExpiresAt], and spread the requests for many clients over time.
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

// KeyReason is the errorDescription of a 403, with which the bank refuses
// the company's key on any signed call. A string type: an undocumented
// description comes back as it is.
type KeyReason string

// The 403 descriptions in the corporate spec (v261113).
const (
	// KeyReasonUnknown: no key with this X-Key-Id, or its application is
	// not approved yet (see [Client.RegistrationStatus]).
	KeyReasonUnknown KeyReason = "Unknown 'X-Key-Id'"
	// KeyReasonNotActive: the provider's agreement is not signed. After it is
	// signed in the cabinet at https://api.monobank.ua/ the key works.
	KeyReasonNotActive KeyReason = "Key is not active: agreement is not signed"
	// KeyReasonInvalidSign: X-Sign does not match the request.
	KeyReasonInvalidSign KeyReason = "Invalid header 'X-Sign'"
)

// KeyReasonOf returns the reason of a 403 in err, or "" if err holds no
// [monobank.APIError] with status 403.
func KeyReasonOf(err error) KeyReason {
	var apiErr *monobank.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		return ""
	}

	return KeyReason(strings.TrimSpace(apiErr.ErrorDescription))
}
