package corporate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// RegistrationState is the state of a corporate-API registration
// request. The bank may add states, so an unknown value still decodes;
// see [RegistrationState.IsTerminal] for when to stop polling.
type RegistrationState string

// Possible RegistrationState values, as the spec lists them for
// /personal/auth/registration/status. An application made through
// [Client.Register] starts in [RegistrationDraft] and has to be
// finished in the cabinet at https://api.monobank.ua/ before the bank
// reviews it.
const (
	// RegistrationDraft — the application was created through the API;
	// the client whose phone is in it has to log in to the cabinet and
	// finish it.
	RegistrationDraft RegistrationState = "Draft"
	// RegistrationWaitSigner — the applicant is neither a FOP nor a
	// director; a FOP or a director has to sign the agreement by
	// scanning the QR code in the cabinet.
	RegistrationWaitSigner RegistrationState = "WaitSigner"
	// RegistrationWaitSignAs — the applicant is a director and has to
	// choose in the cabinet which party signs (the FOP or the company).
	RegistrationWaitSignAs RegistrationState = "WaitSignAs"
	// RegistrationWaitSign — the agreement waits for the owner's
	// signature in the monobank app.
	RegistrationWaitSign RegistrationState = "WaitSign"
	// RegistrationNew — the agreement is signed and the bank is
	// reviewing the application by hand.
	RegistrationNew RegistrationState = "New"
	// RegistrationApproved — the application is approved; KeyID is
	// ready for use.
	RegistrationApproved RegistrationState = "Approved"
	// RegistrationDeclined — the bank declined the application.
	RegistrationDeclined RegistrationState = "Declined"
	// RegistrationSignRejected — signing the agreement was rejected.
	RegistrationSignRejected RegistrationState = "SignRejected"
	// RegistrationSignExpired — the time to sign the agreement ran out.
	RegistrationSignExpired RegistrationState = "SignExpired"
	// RegistrationCanceled — the applicant canceled the application.
	RegistrationCanceled RegistrationState = "Canceled"

	// RegistrationFailed is not a state of an application: it is what
	// /personal/auth/registration answers, with HTTP 200, when it did
	// not save the application. [Client.Register] turns it into
	// [ErrRegistrationFailed].
	RegistrationFailed RegistrationState = "FAILED"
)

// IsTerminal reports whether the application has reached a state it
// will not leave: [RegistrationApproved], [RegistrationDeclined],
// [RegistrationSignRejected], [RegistrationSignExpired] or
// [RegistrationCanceled]. A poller of [Client.RegistrationStatus]
// stops on it. An unknown state is not terminal, so a state the bank
// adds later keeps a poller waiting rather than stopping it early.
func (s RegistrationState) IsTerminal() bool {
	switch s {
	case RegistrationApproved, RegistrationDeclined,
		RegistrationSignRejected, RegistrationSignExpired, RegistrationCanceled:
		return true
	default:
		return false
	}
}

// ErrRegistrationFailed is returned from [Client.Register] when the
// bank answers HTTP 200 with status FAILED ([RegistrationFailed]).
// Per the spec this means the application was not saved because one
// with this key already exists; [Client.RegistrationStatus] with the
// same key shows its state.
var ErrRegistrationFailed = errors.New("corporate: registration not saved: an application with this key already exists")

// MaxRegistrationLogoBytes caps the size of [RegistrationRequest].Logo
// the SDK is willing to ship: 1 MiB. This is the SDK's own guard, not
// a documented bank limit — the spec sets no size or format for the
// logo. The field travels in a signed JSON body, so accidentally
// embedding a multi-MB screenshot would inflate every retry of the
// registration request.
const MaxRegistrationLogoBytes = 1 << 20

// ErrLogoTooLarge is returned from [Client.Register] when
// RegistrationRequest.Logo exceeds [MaxRegistrationLogoBytes].
var ErrLogoTooLarge = errors.New("corporate: registration logo exceeds the size limit")

// RegistrationRequest is the body of POST /personal/auth/registration:
// the initial application for corporate-API approval. All fields are
// required.
//
// Pubkey is a PEM-encoded secp256k1 public key (encoding/json
// automatically base64-encodes []byte for the wire format). Logo is
// the raw bytes of the company logo image, also base64-encoded; the
// spec names no image format. The SDK enforces a 1 MiB cap (see
// [MaxRegistrationLogoBytes]).
//
// Per the spec, both registration endpoints take only X-Time and
// X-Sign ("X-Time | URL"); the SDK additionally sends X-Key-Id (see
// the package documentation).
type RegistrationRequest struct {
	Pubkey        []byte `json:"pubkey"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	ContactPerson string `json:"contactPerson"`
	Phone         string `json:"phone"`
	Email         string `json:"email"`
	Logo          []byte `json:"logo"`
}

// RegistrationResponse is the response of POST
// /personal/auth/registration: it confirms the application was saved.
// Per the spec Status is then [RegistrationDraft]; the other value the
// spec lists, [RegistrationFailed], comes back as
// [ErrRegistrationFailed] instead.
type RegistrationResponse struct {
	Status RegistrationState `json:"status"`
}

// RegistrationStatusRequest is the body of POST
// /personal/auth/registration/status: the same PEM pubkey that was
// submitted at registration — Mono uses it as the application
// identifier.
type RegistrationStatusRequest struct {
	Pubkey []byte `json:"pubkey"`
}

// RegistrationStatusResponse is the response of POST
// /personal/auth/registration/status. The spec returns keyId with
// every state (it is the SHA-1 of the public key), so a non-empty
// KeyID does not mean approval: a poller checks Status. KeyID works as
// the X-Key-Id of the corporate client only after
// [RegistrationApproved].
type RegistrationStatusResponse struct {
	Status RegistrationState `json:"status"`
	KeyID  string            `json:"keyId"`
}

// Register submits a corporate-API registration application. It is
// saved as [RegistrationDraft]: the client whose phone is in it then
// finishes it in the cabinet at https://api.monobank.ua/ and signs the
// agreement, after which the bank reviews it by hand. Poll the state
// via [Client.RegistrationStatus].
//
// The bank reports an application it did not save (one with this key
// already exists) as HTTP 200 with status FAILED; Register returns
// [ErrRegistrationFailed] for it, never a response.
// https://api.monobank.ua/docs/corporate.html#tag/Avtoryzaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1auth~1registration/post
func (c *Client) Register(ctx context.Context, in *RegistrationRequest) (*RegistrationResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if len(in.Logo) > MaxRegistrationLogoBytes {
		return nil, fmt.Errorf("%w: %d bytes (max %d)",
			ErrLogoTooLarge, len(in.Logo), MaxRegistrationLogoBytes)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/personal/auth/registration", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out RegistrationResponse
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	if out.Status == RegistrationFailed {
		return nil, ErrRegistrationFailed
	}
	return &out, nil
}

// RegistrationStatus returns the state of the application submitted
// with pubkeyPEM. Poll until [RegistrationState.IsTerminal]: besides
// [RegistrationApproved] and [RegistrationDeclined] an application can
// end in [RegistrationSignRejected], [RegistrationSignExpired] or
// [RegistrationCanceled]. Polling once a minute to once an hour is a
// normal strategy (approval is manual, no point in rushing).
// https://api.monobank.ua/docs/corporate.html#tag/Avtoryzaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1auth~1registration~1status/post
func (c *Client) RegistrationStatus(ctx context.Context, pubkeyPEM []byte) (*RegistrationStatusResponse, error) {
	body, err := json.Marshal(RegistrationStatusRequest{Pubkey: pubkeyPEM})
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/personal/auth/registration/status", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out RegistrationStatusResponse
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
