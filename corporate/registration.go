package corporate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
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

// MaxRegistrationLogoBytes is the largest [RegistrationRequest].Logo the
// SDK sends: 200 KiB of image bytes, before base64.
//
// The spec asks for a PNG or a JPEG of up to 200 KB that is square
// (width and height differ by at most 5 px). It does not say whether
// KB is 1000 or 1024 bytes, or whether the base64 text counts; the SDK
// takes the more permissive reading, so that it does not refuse a logo
// the bank would accept. The SDK checks the size and the type (see
// [ErrLogoWrongType]); the proportions are left to the bank. (The limit
// for changing the logo later is [MaxUpdateLogoBytes].)
const MaxRegistrationLogoBytes = 200 << 10

// MaxUpdateLogoBytes is the largest [UpdateCompanyRequest].Logo the SDK
// sends: 100 KiB of image bytes, before base64. The spec asks for a
// PNG or a JPEG of up to 100 KB that is square (width and height
// differ by at most 5 px) and, as for [MaxRegistrationLogoBytes], does
// not say whether KB is 1000 or 1024 bytes; the SDK takes the more
// permissive reading. The SDK checks the size and the type (see
// [ErrLogoWrongType]); the proportions are left to the bank.
const MaxUpdateLogoBytes = 100 << 10

// ErrLogoTooLarge is returned from [Client.Register] when
// RegistrationRequest.Logo exceeds [MaxRegistrationLogoBytes], and from
// [Client.UpdateCompany] when UpdateCompanyRequest.Logo exceeds
// [MaxUpdateLogoBytes]. Nothing is sent in either case.
var ErrLogoTooLarge = errors.New("corporate: logo exceeds the size limit")

// ErrLogoWrongType is returned from [Client.Register] and
// [Client.UpdateCompany] when Logo does not start with the bytes that open
// every PNG or JPEG file, the two formats the spec takes. Nothing is sent. The
// usual cause is a base64 text or a data: URL in place of the bytes of the
// image file: the SDK encodes the bytes itself. An empty logo, for example
// after a file that could not be read, is refused by Register, where the logo
// is required, but in an update it means "not set".
var ErrLogoWrongType = errors.New("corporate: logo is empty or not a PNG or JPEG image")

// ErrInvalidRegistration is returned from [Client.Register] when a field of
// the request is outside the limits of the published spec: name, description
// or contactPerson longer than [RegistrationRequest] allows, or a phone that is
// not 10 or 12 digits. Nothing is sent. The error text names the field and its
// limit, never its value.
var ErrInvalidRegistration = errors.New("corporate: invalid registration request")

// Limits of the RegistrationKeyRequest schema, in characters.
const (
	maxRegistrationNameLength          = 200
	maxRegistrationDescriptionLength   = 94
	maxRegistrationContactPersonLength = 100
)

// checkRegistrationLength counts characters, as maxLength does: a Cyrillic
// letter is one, though it is two bytes.
func checkRegistrationLength(field, value string, maxLen int) error {
	if utf8.RuneCountInString(value) > maxLen {
		return fmt.Errorf("%w: %s must be at most %d characters", ErrInvalidRegistration, field, maxLen)
	}

	return nil
}

// validRegistrationPhone reports whether phone is 10 or 12 ASCII digits.
func validRegistrationPhone(phone string) bool {
	if len(phone) != 10 && len(phone) != 12 {
		return false
	}
	for i := 0; i < len(phone); i++ {
		if phone[i] < '0' || phone[i] > '9' {
			return false
		}
	}

	return true
}

// checkRegistrationRequest checks the fields that have a limit in the spec's
// RegistrationKeyRequest schema. The logo is checked apart, as it has its own
// error. The rules only the bank can apply (a unique name, an email not used by
// another application) and an empty name or contactPerson are left to it.
func checkRegistrationRequest(in *RegistrationRequest) error {
	if err := checkRegistrationLength("name", in.Name, maxRegistrationNameLength); err != nil {
		return err
	}
	if err := checkRegistrationLength("description", in.Description, maxRegistrationDescriptionLength); err != nil {
		return err
	}
	if err := checkRegistrationLength("contactPerson", in.ContactPerson, maxRegistrationContactPersonLength); err != nil {
		return err
	}
	if !validRegistrationPhone(in.Phone) {
		return fmt.Errorf("%w: phone must be 10 or 12 digits, without a plus or spaces", ErrInvalidRegistration)
	}

	return nil
}

// checkLogoSize returns an error that matches [ErrLogoTooLarge] when a
// logo of size bytes is larger than limit.
func checkLogoSize(size, limit int) error {
	if size > limit {
		return fmt.Errorf("%w: %d bytes (max %d)", ErrLogoTooLarge, size, limit)
	}

	return nil
}

// The bytes that open every PNG file (its signature) and every JPEG file (the
// SOI marker and the first byte of the marker after it).
const (
	pngSignature = "\x89PNG\r\n\x1a\n"
	jpegStart    = "\xff\xd8\xff"
)

// checkLogoType returns [ErrLogoWrongType] when logo does not start as a PNG or
// a JPEG. The rest of the image is not read: whether it is whole and square is
// for the bank to say.
func checkLogoType(logo []byte) error {
	if bytes.HasPrefix(logo, []byte(pngSignature)) || bytes.HasPrefix(logo, []byte(jpegStart)) {
		return nil
	}

	return ErrLogoWrongType
}

// RegistrationRequest is the body of POST /personal/auth/registration:
// the initial application for corporate-API approval. All fields are
// required.
//
// Pubkey is a PEM-encoded secp256k1 public key (encoding/json
// automatically base64-encodes []byte for the wire format). Logo is
// the raw bytes of the company logo image, as in the image file, also
// base64-encoded by encoding/json: a square PNG or JPEG, at most
// [MaxRegistrationLogoBytes]. [Client.Register] checks the size
// ([ErrLogoTooLarge]) and the first bytes ([ErrLogoWrongType]); that the
// image is square is left to the bank.
//
// The spec also sets these limits, and per the spec the bank answers 400 to
// a request outside them. [Client.Register] checks the first four below
// before any request is made and returns [ErrInvalidRegistration], naming the
// field and never its value. Lengths are in characters, not bytes:
//   - Name: at most 200 characters, and not the name of a company already
//     registered (case and spaces are ignored; the SDK cannot know that);
//   - Description (what the API is used for): at most 94 characters;
//   - ContactPerson: at most 100 characters;
//   - Phone: 10 or 12 ASCII digits, without a plus or spaces;
//   - Email: not the one of another application that is still
//     [RegistrationDraft] or [RegistrationNew] (the SDK cannot know that
//     either).
//
// An empty Name or ContactPerson and a malformed Email, which the spec lists
// as 400 errors too, are left to the bank: the format of Email is not checked.
//
// An empty Pubkey means the key of the client's maker
// ([github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth.CorpAuthMaker.PublicKeyPEM]);
// another key than the maker's is [ErrPublicKeyMismatch]. A maker of your own
// without PublicKeyPEM cannot tell its key: then Pubkey is required
// ([ErrNoPublicKey]) and is sent as given, unparsed.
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
// /personal/auth/registration/status and /personal/auth/registration/cancel:
// the same PEM pubkey that was
// submitted at registration — Mono uses it as the application
// identifier.
type RegistrationStatusRequest struct {
	Pubkey []byte `json:"pubkey"`
}

// RegistrationStatusResponse is the response of POST
// /personal/auth/registration/status. A poller checks Status: a
// non-empty KeyID does not mean approval, and before it KeyID may be
// empty. KeyID (the SHA-1 of the public key) works as the X-Key-Id of the
// corporate client only after [RegistrationApproved].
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
// [ErrRegistrationFailed] for it, never a response. If the answer has an
// errCode, an errorCode or an errorDescription too, the error also wraps the
// *monobank.APIError with it.
//
// A nil request is [ErrNilRequest], a logo over [MaxRegistrationLogoBytes] is
// [ErrLogoTooLarge], an empty logo or one that does not start as a PNG or a
// JPEG is [ErrLogoWrongType], and then a name, description, contactPerson or
// phone outside the limits listed at [RegistrationRequest] is
// [ErrInvalidRegistration], in that order; in each case nothing is sent.
// The email is not checked, see [RegistrationRequest].
//
// The bank checks X-Sign with the public key from the body, so
// [RegistrationRequest].Pubkey has to be the one the client signs with:
// an empty one is filled in, another one is [ErrPublicKeyMismatch]
// (see [RegistrationRequest]). As the spec says, X-Key-Id is not sent.
//
// The request is sent once, also with monobank.WithUnsafeRetries: the bank
// refuses a second application with the same key. After a timeout or a 5xx
// the application may have been saved, and [Client.RegistrationStatus] shows
// it; the same holds for an answer that cannot be read or has no status,
// which is an error that says so.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1auth~1registration/post
func (c *Client) Register(ctx context.Context, in *RegistrationRequest) (*RegistrationResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := checkLogoSize(len(in.Logo), MaxRegistrationLogoBytes); err != nil {
		return nil, err
	}
	if err := checkLogoType(in.Logo); err != nil {
		return nil, err
	}
	if err := checkRegistrationRequest(in); err != nil {
		return nil, err
	}
	key, err := c.registrationKey(in.Pubkey)
	if err != nil {
		return nil, err
	}
	filled := *in
	filled.Pubkey = key
	body, err := reqtext.Marshal(filled, "corporate", ErrInvalidRegistration)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/personal/auth/registration", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	const what = "the application"
	var out RegistrationResponse
	seen, err := c.create(req, withoutKeyID{c.authMaker.New("")}, what, &out)
	defer seen.Done()
	if err != nil {
		var refused *monobank.APIError
		if nofield.Beside(err, &out) && out.Status == RegistrationFailed && errors.As(err, &refused) {
			return nil, fmt.Errorf("%w: %w", ErrRegistrationFailed, refused)
		}

		return nil, err
	}
	if err := requireField(seen, "status", string(out.Status)); err != nil {
		return nil, mayExist(what, err)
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
//
// The key is the application's identifier, and the bank checks X-Sign with
// it. Pass nil to use the key the client signs with; another key is
// [ErrPublicKeyMismatch]. If the client's maker cannot tell its key, a nil
// one is [ErrNoPublicKey] and any other is sent as given. As the spec says,
// X-Key-Id is not sent.
//
// The call only reads, so it is retried like a GET although it is a POST. An
// answer without status, or without keyId when the status is
// [RegistrationApproved], is an error wrapping monobank.ErrEmptyResponse. In
// the other states an empty KeyID is not an error: the spec promises the
// keyId after the approval.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1auth~1registration~1status/post
func (c *Client) RegistrationStatus(ctx context.Context, pubkeyPEM []byte) (*RegistrationStatusResponse, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	var out RegistrationStatusResponse
	if err := c.registrationByKey(ctx, "/personal/auth/registration/status", pubkeyPEM, readpost.Mark, &out); err != nil {
		return nil, err
	}
	if err := requireField(seen, "status", string(out.Status)); err != nil {
		return nil, err
	}
	if out.Status == RegistrationApproved {
		if err := requireField(seen, "keyId", out.KeyID); err != nil {
			return nil, err
		}
	}
	return &out, nil
}

// RegistrationCancelResponse reports the state after cancellation.
// The bank currently returns [RegistrationCanceled].
type RegistrationCancelResponse struct {
	Status RegistrationState `json:"status"`
}

// RegistrationCancel cancels a draft or an application awaiting a
// signature or review. The bank refuses approved or closed applications.
// The key is given as in [Client.RegistrationStatus]: nil means the one the
// client signs with. X-Key-Id is not sent.
//
// The request is sent once, without the client's automatic retries,
// even with monobank.WithUnsafeRetries: if the bank canceled the
// application and only the answer was lost, a retry would be refused
// as a cancellation of a closed application and report work that was
// done as a failure. After a timeout or a 5xx the application may
// already be canceled; [Client.RegistrationStatus] shows its state.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1auth~1registration~1cancel/post
func (c *Client) RegistrationCancel(ctx context.Context, pubkeyPEM []byte) (*RegistrationCancelResponse, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	var out RegistrationCancelResponse
	if err := c.registrationByKey(noretry.With(ctx), "/personal/auth/registration/cancel", pubkeyPEM, nil, &out); err != nil {
		return nil, err
	}
	if err := requireField(seen, "status", string(out.Status)); err != nil {
		return nil, notsent.Openf("corporate: the application may have been canceled: %w", err)
	}
	return &out, nil
}

// registrationByKey calls mark, if any, on the request before it is sent.
func (c *Client) registrationByKey(ctx context.Context, path string, pubkeyPEM []byte, mark func(*http.Request), out any) error {
	pubkeyPEM, err := c.registrationKey(pubkeyPEM)
	if err != nil {
		return err
	}
	body, err := reqtext.Marshal(RegistrationStatusRequest{Pubkey: pubkeyPEM}, "corporate", nil)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	if mark != nil {
		mark(req)
	}

	return c.do(req, withoutKeyID{c.authMaker.New("")}, lenient.Strict(out), http.StatusOK)
}
