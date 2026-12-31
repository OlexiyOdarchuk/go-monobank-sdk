// Package corporate is the client for monobank's Corporate Open API,
// including monoKEP (digital document signatures). Every request is
// ECDSA-signed with X-Time and X-Sign, and carries X-Key-Id. Only the
// registration calls go without X-Key-Id, as the spec says: there is no
// approved key id yet, and the bank
// checks X-Sign with the public key from the request body. Calls about
// an approved client also carry its request-id in X-Request-Id; the
// initial /personal/auth/request carries the requested permissions in
// X-Permissions (see [Client.Auth]).
//
// Full client onboarding:
//
//  1. [Client.Register] (POST /personal/auth/registration) — send
//     your pubkey + company metadata to the bank. The application is
//     saved as a draft: finish it and sign the agreement in the
//     cabinet at https://api.monobank.ua/, then wait for manual
//     approval.
//  2. [Client.RegistrationStatus] — poll periodically until
//     [RegistrationState.IsTerminal], checking Status, not KeyID: only
//     after [RegistrationApproved] is KeyID sure to be there and does it
//     work as X-Key-Id.
//  3. [Client.Auth] — request access to a specific client's data,
//     limited by permissions ([auth.PermSt], [auth.PermPI],
//     [auth.PermFOP]). Show the returned AcceptURL to the client.
//     Permission "j" ([auth.PermJar], jars) needs [Client.AuthWithOptions].
//  4. [Client.CheckAuth] — poll periodically until the client
//     approves (see [IsAuthPending]; a declined request is a 401 too,
//     [AuthReasonOf] tells them apart), or wait for the bank's GET
//     request to your X-Callback URL. [Client.CheckAuthStatus] polls
//     the same way and also returns until when the access is valid
//     ([AccessStatus]).
//  5. [Client.ClientInfo] / [Client.Transactions] — call with the
//     request-id from step 3. [Client.Transactions] reads one window
//     of the statement; [Client.TransactionsRange] and
//     [Client.TransactionsRangeIter] slice a longer range into
//     windows and return the rows at once or one by one.
//     [Client.SetWebHook] takes no request-id: the webhook is one per
//     company.
//
// Auxiliary surfaces:
//
//   - [Client.GetSettings] — your company's profile (pubkey, name,
//     logo, contacts, which permissions you may request, configured
//     webhook, and the latest request to change the permissions or the
//     name).
//   - Changing the company: [Client.UpdateCompany] sets the email,
//     phone, logo and permissions. [Client.Rename] asks for a new name,
//     which the owner signs in the monobank app and an operator
//     reviews; [Client.RenameCancel] withdraws that request.
//   - [Client.RegistrationCancel] cancels an application that is not
//     approved yet.
//   - [Client.Grants] lists active grants with masked request IDs, one
//     page per call; [Client.GrantsIter] reads all pages within the bank's
//     limit.
//   - [Client.RevokeGrant] takes back a client's access by its
//     request-id.
//   - monoKEP: [Client.SignatureCreate] / [Client.SignatureStatus] /
//     [Client.SignatureCancel] — create a deeplink that the signer
//     opens in the Mono mobile app to sign documents. Set
//     [Document.HashType] to [HashDstu256]: the spec calls Gost
//     outdated and the bank reads an omitted hashType as Gost, so the SDK
//     refuses an empty one. [SignatureStatusResponse.IsFinished] says when
//     to stop polling.
//   - Webhook events the bank sends to you carry the bank's X-Key-Id
//     and X-Sign: check them with [VerifyBankSignature] or serve them
//     with [BankRequestHandler].
//   - The request to a monoKEP callbackUrl
//     ([SignatureCreateRequest.CallbackURL]) goes to
//     [SignatureCallbackHandler]. The spec (v261113) does not mention a
//     signature; monobank staff said in the developer chat on 2026-12-14
//     that the callback carries no X-Key-Id or X-Sign. The handler passes
//     on only the request id; read the state with [Client.SignatureStatus].
//
// [AuthOptions.DisableDeeplink] of [Client.AuthWithOptions] stops the
// bank from sending the client back to your app after the client
// answers an access request.
//
// [Client.SignatureCancel], [Client.RegistrationCancel],
// [Client.RenameCancel], [Client.Rename] and [Client.RevokeGrant] are
// sent once, even with monobank.WithUnsafeRetries: a retry after a lost
// answer would report work that was done as a failure. So are
// [Client.Auth], [Client.Register] and [Client.SignatureCreate], where a
// repeat could make a second request. [Client.RegistrationStatus] is a POST
// that only reads and is retried like a GET.
//
// An answer without an id, a link or a status that the call is made for is an
// error wrapping monobank.ErrEmptyResponse. After a create call it says that
// the request may have been created, and after [Client.RevokeGrant],
// [Client.Rename] and [Client.RenameCancel] that the operation may have been
// done and where to look. The last two also check the state of the request in
// the answer. An answer with an errCode, an errorCode or an
// errorDescription that is not blank is a [monobank.APIError], whatever its
// status.
// In an answer that tells the access, a status or what a change did, a repeated
// key of a field that is read is an error.
//
// Text that is not UTF-8 in a request, for example in windows-1251, is an error
// that names the field, and nothing is sent. It matches the error of the call for
// a bad request, such as [ErrInvalidSignatureRequest], or [ErrEmptyID] for an
// id.
package corporate

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrEmptyAuthMaker is returned from [New] when authMaker is nil, a nil
// [*auth.CorpAuthMaker] included.
var ErrEmptyAuthMaker = errors.New("corporate: authMaker is nil")

// ErrNilRequest is returned from endpoints that take a body when nil
// is passed.
var ErrNilRequest = errors.New("corporate: request body is nil")

// ErrEmptyID is returned by [Client.Transactions], [Client.TransactionsRange]
// and [Client.TransactionsRangeIter] when the account id is empty or blank.
// No request is sent. The error text names the argument: "corporate: empty identifier:
// accountID".
// Every call that takes a request ID returns the same error for an empty or
// blank one, and its text ends with ": requestID". It also returns it for a
// request ID with spaces at its ends or a control character, and says so in
// the text; so it does for an account id or a request ID that is not UTF-8.
var ErrEmptyID = errors.New("corporate: empty identifier")

// errEmptyAccountID is ErrEmptyID with the name of the argument, because the
// calls that take an account id take a request id too.
var errEmptyAccountID = fmt.Errorf("%w: accountID", ErrEmptyID)

// checkAccountID refuses an account id that cannot be a part of the path.
func checkAccountID(id string) error {
	if pathid.Invalid(id) {
		return errEmptyAccountID
	}

	return reqtext.String(id, "accountID", "corporate", ErrEmptyID)
}

// Client is the corporate Open API client.
type Client struct {
	c         monobank.Client
	authMaker auth.CorpAuthMakerAPI
	// allowInsecureCallback bypasses the https check for X-Callback and
	// the monoKEP callbackUrl. Default false.
	allowInsecureCallback bool

	// grantsPace counts the requests of Grants and GrantsIter, which share
	// one limit. A pointer, so copies of the client share it too.
	grantsPace *grantsPace

	// now is a test seam for the range helpers; nil means time.Now.
	now func() time.Time
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}

	return time.Now()
}

// New returns a corporate [Client] that uses authMaker to sign every
// outgoing request. authMaker is usually built via
// [auth.NewCorpAuthMaker].
//
//	maker, err := auth.NewCorpAuthMaker(privPEM)
//	if err != nil {
//		return err
//	}
//	cli, err := corporate.New(maker)
//	if err != nil {
//		return err
//	}
//	tok, err := cli.Auth(ctx, "https://yourapp/cb", auth.PermSt)
//	if err != nil {
//		return err
//	}
func New(authMaker auth.CorpAuthMakerAPI, opts ...monobank.Option) (*Client, error) {
	if maker, ok := authMaker.(*auth.CorpAuthMaker); authMaker == nil || ok && maker == nil {
		return nil, ErrEmptyAuthMaker
	}
	c := &Client{
		c:          monobank.New(opts...),
		authMaker:  authMaker,
		grantsPace: &grantsPace{},
	}
	undocopt.Install(&c.c, undocumented)

	return c, nil
}

// Close releases the client's background resources (see
// [monobank.Client.Close]).
func (c *Client) Close() error { return c.c.Close() }

// doneBy sends a write from whose answer nothing is needed. An empty body or
// any whole JSON value is a success, and anything else, such as a page of a
// proxy, an error that says that the operation may have been done.
func (c *Client) doneBy(req *http.Request, a auth.Authorizer) error {
	return c.do(req, a, new(errcode.Unneeded), http.StatusOK, http.StatusNoContent)
}

// do dispatches req through a copy of the base client that signs with
// the given per-request authorizer. The base client calls it on every
// attempt, after the limiter wait, so each attempt carries a fresh
// X-Time; signing once here would send retries with the first one.
func (c *Client) do(req *http.Request, a auth.Authorizer, v any, statuses ...int) error {
	signed := c.c
	monobank.WithAuth(a)(&signed)

	*req = *req.WithContext(errcode.Strict(req.Context())) // see package errcode

	return signed.Do(req, v, statuses...)
}
