package corporate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
)

// SignatureRequestTTL is how long a monoKEP request stays valid on
// Mono's side. After this window every unsigned document moves to
// [DocExpired] and the deeplink stops working. Used in godoc and
// available to callers who poll status.
const SignatureRequestTTL = 72 * time.Hour

// DocumentStatus is the state of a single document in a monoKEP
// request.
type DocumentStatus string

// Possible DocumentStatus values.
const (
	// DocPending — the document is awaiting a signature.
	DocPending DocumentStatus = "pending"
	// DocSigned — the document has been signed by every required
	// signer.
	DocSigned DocumentStatus = "signed"
	// DocCanceled — the request was canceled (by the client or via
	// [Client.SignatureCancel]).
	DocCanceled DocumentStatus = "canceled"
	// DocExpired — the request has expired ([SignatureRequestTTL]).
	DocExpired DocumentStatus = "expired"
)

// HashType is the algorithm [Document.Hash] was computed with.
type HashType string

// Possible HashType values.
const (
	// HashGost — ГОСТ 34.311-95. Mono applies it when the field is
	// omitted, so leaving HashType unset also yields Gost.
	//
	// Deprecated: the spec (v261113) calls Gost "застарілий, не
	// використовуйте" (outdated, do not use it) and asks for
	// [HashDstu256]. An omitted [Document.HashType] still means Gost,
	// so set HashDstu256 explicitly.
	HashGost HashType = "Gost"
	// HashDstu256 — ДСТУ 7564:2014 "Купина-256". The spec says to send
	// this value ("Передавайте Dstu256").
	HashDstu256 HashType = "Dstu256"
)

// Document type values the spec allows for [Document.Type]. They are
// untyped string constants, so they fit the string field as is.
const (
	DocTypePDF   = "pdf"
	DocTypeDOC   = "doc"
	DocTypeDOCX  = "docx"
	DocTypeODT   = "odt"
	DocTypeJSON  = "json"
	DocTypeXML   = "xml"
	DocTypeHTML  = "html"
	DocTypePNG   = "png"
	DocTypeJPG   = "jpg"
	DocTypeJPEG  = "jpeg"
	DocTypeOther = "other"
)

// Document describes a document to sign (on a request) or its
// current state (on a response). Status and Signers are populated
// only in [Client.SignatureStatus] responses.
//
// On a request the spec requires Name, Hash and Type; HashType and
// Link are optional. Hash is the document hash in HEX, computed with
// the algorithm named by [Document.HashType]. Set HashType to
// [HashDstu256] and hash the document with DSTU 7564 (Kupyna-256): the
// bank reads an omitted HashType as [HashGost], which the spec calls
// outdated, and the SDK does not fill it in. Type is one of the
// DocType constants ([DocTypePDF] and so on; the bank answers another
// value with 400 "invalid document type"). The SDK does not check
// Type and leaves an empty one out of the body, so set it.
type Document struct {
	Name     string         `json:"name"`
	Hash     string         `json:"hash"`
	HashType HashType       `json:"hashType,omitempty"`
	Type     string         `json:"type,omitempty"`
	Link     string         `json:"link,omitempty"`
	Status   DocumentStatus `json:"status,omitempty"`
	Signers  []Signer       `json:"signers,omitempty"`
}

// Signer is a single party that signed the document via monoKEP.
// TIN is the РНОКПП (a personal taxpayer ID); EDRPOU/Company/Post
// are populated when the signer signed on behalf of a legal entity.
type Signer struct {
	Name       string `json:"name"`
	TIN        string `json:"tin"`
	CertSerial string `json:"certSerial"`
	Signature  string `json:"signature"` // base64
	Date       string `json:"date"`      // ISO-8601
	EDRPOU     string `json:"edrpou,omitempty"`
	Company    string `json:"company,omitempty"`
	Post       string `json:"post,omitempty"`
}

// SignatureCreateRequest is the body of POST
// /personal/signature/create. Documents must contain 1..10 elements.
// CallbackURL (optional) — Mono POSTs to it on status changes, with a
// body shaped like [SignatureStatusResponse]. The spec (v261113) does
// not say that this request is signed, and does not say it is
// unsigned. [BankRequestHandler] answers a request without X-Sign with
// 401 and is not meant for this callback; take it on your own
// endpoint, treat it as a hint and confirm the state with
// [Client.SignatureStatus] before acting on it. Look up only a
// requestId that you got from [Client.SignatureCreate]; ignore any
// other value. RedirectURL (optional) is where the client is sent
// after signing.
//
// OneSigner is not in the published spec (v261113): the request
// schema has only documents, callbackUrl and redirectUrl. The SDK
// sends oneSigner only when OneSigner is set, so leave it nil unless
// you have confirmed that the bank honors it. The spec's 400 examples
// mention a signingPermission (PHYSICS, LEGAL_ENTITY or ANY) that the
// request schema does not define; the SDK does not send it.
type SignatureCreateRequest struct {
	Documents   []Document `json:"documents"`
	OneSigner   *bool      `json:"oneSigner,omitempty"`
	CallbackURL string     `json:"callbackUrl,omitempty"`
	RedirectURL string     `json:"redirectUrl,omitempty"`
}

// SignatureCreateResponse is the response of /create. RequestID is
// used for subsequent status polling / cancellation. Deeplink is the
// link the signer opens in the Mono mobile app.
//
// In slog and fmt output RequestID is hidden and Deeplink keeps only
// its scheme and host (only the scheme, if it is not a web address); the
// JSON is the wire format and is not masked.
type SignatureCreateResponse struct {
	RequestID string `json:"requestId"`
	Deeplink  string `json:"deeplink"`
}

// SignatureStatusResponse is the body of GET
// /personal/signature/status: the request id plus an array of
// documents with their current status and signer data. Per the spec,
// the POST sent to [SignatureCreateRequest.CallbackURL] has the same
// structure.
type SignatureStatusResponse struct {
	RequestID string     `json:"requestId,omitempty"`
	Documents []Document `json:"documents"`
}

// SignatureCreate creates a request to sign documents via monoKEP.
// The request is valid for 3 days. After creation pass
// [SignatureCreateResponse.Deeplink] to the signer (as a QR code or
// a clickable link).
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-monoKEP/paths/~1personal~1signature~1create/post
func (c *Client) SignatureCreate(ctx context.Context, in *SignatureCreateRequest) (*SignatureCreateResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/personal/signature/create", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out SignatureCreateResponse
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// SignatureStatus returns the current state of a monoKEP request by
// requestID: the status of each document and signer data when
// somebody has already signed.
//
// X-Sign covers X-Time and the path; per the spec the query parameters
// are not signed. The same applies to [Client.SignatureCancel].
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-monoKEP/paths/~1personal~1signature~1status/get
//
// An empty or blank requestID returns [ErrEmptyID] before the request.
func (c *Client) SignatureStatus(ctx context.Context, requestID string) (*SignatureStatusResponse, error) {
	if strings.TrimSpace(requestID) == "" {
		return nil, fmt.Errorf("%w: requestID", ErrEmptyID)
	}
	u := url.URL{
		Path:     "/personal/signature/status",
		RawQuery: url.Values{"requestId": {requestID}}.Encode(),
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.RequestURI(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out SignatureStatusResponse
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// SignatureCancel cancels a pending monoKEP request. After
// cancellation every document in the request moves to DocCanceled
// and the deeplink stops working.
//
// The request is sent once, without the client's automatic retries: if
// the bank canceled it and only the answer was lost, a retry could
// report a cancellation that worked as a failure. After a timeout or a
// 5xx the request may already be canceled; [Client.SignatureStatus]
// shows whether it is.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-monoKEP/paths/~1personal~1signature~1cancel/delete
//
// An empty or blank requestID returns [ErrEmptyID] before the request.
func (c *Client) SignatureCancel(ctx context.Context, requestID string) error {
	if strings.TrimSpace(requestID) == "" {
		return fmt.Errorf("%w: requestID", ErrEmptyID)
	}
	u := url.URL{
		Path:     "/personal/signature/cancel",
		RawQuery: url.Values{"requestId": {requestID}}.Encode(),
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodDelete, u.RequestURI(), http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.do(req, c.authMaker.New(""), nil, http.StatusOK)
}
