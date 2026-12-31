package corporate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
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
	// DocSigned is the bank's word: the spec lists the value for
	// "Статус підпису" (the status of the signature) and does not say how
	// many signers that takes. The SDK does not verify the signature, see
	// [SignatureStatusResponse.IsSigned].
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
	// omitted, so [Client.SignatureCreate] refuses an unset HashType.
	//
	// Deprecated: the spec (v261113) calls Gost "застарілий, не
	// використовуйте" (outdated, do not use it) and asks for
	// [HashDstu256].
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
// On a request the spec requires Name, Hash and Type; Link is optional.
// Hash is the document hash in HEX, 64 digits for both algorithms of the spec
// (for another HashType the SDK only checks that it is HEX), computed with
// the algorithm named by [Document.HashType]. Set HashType to
// [HashDstu256] and hash the document with DSTU 7564 (Kupyna-256). The
// spec lets HashType be left out, but the bank then takes [HashGost], which
// the spec calls outdated, so [Client.SignatureCreate] requires it. Type
// is one of the DocType constants ([DocTypePDF] and so on). The SDK
// refuses an empty Type and leaves the value to the bank, which answers
// an unknown one with 400 "invalid document type". Link is not checked.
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
// TIN is the РНОКПП (a personal taxpayer ID). The spec gives it as text;
// [Client.SignatureStatus] also takes a JSON number, for EDRPOU too, which
// cannot have leading zeros: a TIN with fewer than 10 digits, or an EDRPOU with
// fewer than 8, has lost them. EDRPOU/Company/Post
// are populated when the signer signed on behalf of a legal entity.
type Signer struct {
	Name string `json:"name"`
	// TIN is empty when the bank did not send it, so a comparison with the
	// expected person must fail then.
	TIN        string `json:"tin"`
	CertSerial string `json:"certSerial"`
	Signature  string `json:"signature"` // base64
	Date       string `json:"date"`      // ISO-8601
	EDRPOU     string `json:"edrpou,omitempty"`
	Company    string `json:"company,omitempty"`
	Post       string `json:"post,omitempty"`
}

// signatureStatusWire is the JSON of a [SignatureStatusResponse]. It and the
// types below stand in for the public ones, because an UnmarshalJSON of
// Signer would be promoted into structs that embed it.
type signatureStatusWire struct {
	RequestID string         `json:"requestId"`
	Documents []documentWire `json:"documents"`
}

// strictStatus are the fields of it that must not look absent: who signed is
// what a signature is checked by, and an EDRPOU tells a company from a person.
var strictStatus = []string{
	"requestId", "documents", "documents[]", "documents[].status",
	"documents[].signers", "documents[].signers[]", "documents[].signers[].tin", "documents[].signers[].edrpou",
}

func (w signatureStatusWire) response() SignatureStatusResponse {
	out := SignatureStatusResponse{RequestID: w.RequestID}
	for _, d := range w.Documents {
		out.Documents = append(out.Documents, d.document())
	}

	return out
}

func (w signatureStatusWire) LogValue() slog.Value { return w.response().LogValue() }

func (w signatureStatusWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

type documentWire struct {
	Document
	// Shallower than Document.Signers, so encoding/json fills this one.
	Signers []signerWire `json:"signers"`
}

func (w documentWire) document() Document {
	for _, s := range w.Signers {
		w.Document.Signers = append(w.Document.Signers, s.signer())
	}

	return w.Document
}

func (w documentWire) LogValue() slog.Value { return w.document().LogValue() }

func (w documentWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

type signerWire struct {
	Signer
	// Shallower than those of Signer, so encoding/json fills these.
	TIN    textOrNumber `json:"tin"`
	EDRPOU textOrNumber `json:"edrpou"`
}

func (w signerWire) signer() Signer {
	w.Signer.TIN, w.Signer.EDRPOU = string(w.TIN), string(w.EDRPOU)

	return w.Signer
}

func (w signerWire) LogValue() slog.Value { return w.signer().LogValue() }

func (w signerWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// SignatureCreateRequest is the body of POST
// /personal/signature/create. Documents must contain 1..10 elements.
// CallbackURL (optional) — Mono POSTs to it on status changes, with a
// body shaped like [SignatureStatusResponse]. The spec (v261113) does
// not mention a signature; monobank staff said in the developer chat on
// 2026-12-14 that the callback carries no X-Key-Id or X-Sign. Serve it
// with [SignatureCallbackHandler] on a path of its own with a random
// segment, and read the state with [Client.SignatureStatus]. A callback
// may never arrive, so poll the state as well. RedirectURL (optional) is where the client is sent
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

// IsSigned reports whether every document has the status [DocSigned]. It is
// false when there are no documents, and when a listed signer has no TIN or no
// Signature: the spec requires both, and without them there is nothing to
// check. A signed document without Signers counts, as the list is optional.
//
// It repeats what the bank says: the SDK does not verify the signatures. Before
// you rely on them, compare the documents and their Hash with those you sent,
// and the Signers with whom you expect. The spec: "Для підписаних документів
// повертається список підписантів із підписом клієнта (signature, base64);
// підпис можна перевірити, зокрема, на https://czo.gov.ua/verify." (signed
// documents come with the list of signers and the client's signature, which can
// be verified there among other places).
func (r SignatureStatusResponse) IsSigned() bool {
	return r.every(func(d Document) bool {
		return d.Status == DocSigned && !slices.ContainsFunc(d.Signers, func(s Signer) bool {
			return strings.TrimSpace(s.TIN) == "" || strings.TrimSpace(s.Signature) == ""
		})
	})
}

// IsFinished reports whether every document has a status it will not leave:
// [DocSigned], [DocCanceled] or [DocExpired]. A poller of
// [Client.SignatureStatus] stops on it. An unknown status is not final, so a
// status the bank adds later keeps a poller waiting rather than stopping it
// early; stop after [SignatureRequestTTL] in any case. It is false when there
// are no documents.
func (r SignatureStatusResponse) IsFinished() bool {
	return r.every(func(d Document) bool {
		return d.Status == DocSigned || d.Status == DocCanceled || d.Status == DocExpired
	})
}

func (r SignatureStatusResponse) every(ok func(Document) bool) bool {
	return len(r.Documents) > 0 &&
		!slices.ContainsFunc(r.Documents, func(d Document) bool { return !ok(d) })
}

// SignatureCreate creates a request to sign documents via monoKEP.
// The request is valid for 3 days. After creation pass
// [SignatureCreateResponse.Deeplink] to the signer (as a QR code or
// a clickable link).
//
// Nothing is sent, and the error matches [ErrInvalidSignatureRequest], when
// there are not 1 to 10 documents, when one has no Name, Type or HashType or
// a Hash that is not hex digits (64 of them for [HashDstu256] and
// [HashGost]), or when CallbackURL, if set, is not
// an https URL (http on localhost or a loopback IP) without userinfo, a
// fragment, whitespace or characters outside ASCII, or may be read as another
// address (see [Client.SetWebHook]). The spec does not require
// https; [Client.AllowInsecureCallback] lets http through, for tests and
// debugging. RedirectURL and Link are
// sent as given. A nil request is [ErrNilRequest].
//
// The request is sent once, also with monobank.WithUnsafeRetries: the spec
// asks not to create a second request for a document while the first is not
// finished. After a timeout or a 5xx the first may exist. An answer that
// cannot be read, has an errCode, an errorCode or
// an errorDescription that is not blank, or no requestId or deeplink, is an error;
// if it has the requestId, the response is returned with the error, so
// that the request can be canceled with [Client.SignatureCancel].
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-monoKEP/paths/~1personal~1signature~1create/post
func (c *Client) SignatureCreate(ctx context.Context, in *SignatureCreateRequest) (*SignatureCreateResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := checkSignatureRequest(in, c.allowInsecureCallback); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "corporate", ErrInvalidSignatureRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/personal/signature/create", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	const what = "the monoKEP request"
	var out SignatureCreateResponse
	seen, err := c.create(req, c.authMaker.New(""), what, &out)
	defer seen.Done()
	if err != nil {
		if nofield.Beside(err, &out) && strings.TrimSpace(out.RequestID) != "" {
			return &out, err
		}

		return nil, err
	}
	if err := requireField(seen, "requestId", out.RequestID); err != nil {
		return nil, mayExist(what, err)
	}
	if err := requireField(seen, "deeplink", out.Deeplink); err != nil {
		return &out, mayExist(what, err)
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
// A requestID that is empty, blank, or has spaces at its ends or a control
// character returns [ErrEmptyID] before the request. An answer without
// requestId or the status of a document, which the spec requires, is an error
// wrapping monobank.ErrEmptyResponse; the response beside it holds what could
// be read. An answer about another request is an error without a result. Another
// field of an unexpected JSON type reads as absent, but for the list of signers
// and their TIN and EDRPOU, where it is an error.
//
// The SDK does not verify the signatures, see
// [SignatureStatusResponse.IsSigned].
func (c *Client) SignatureStatus(ctx context.Context, requestID string) (*SignatureStatusResponse, error) {
	if err := checkRequestID(requestID); err != nil {
		return nil, err
	}
	u := url.URL{
		Path:     "/personal/signature/status",
		RawQuery: url.Values{"requestId": {requestID}}.Encode(),
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.RequestURI(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var wire signatureStatusWire
	if err := c.do(req, c.authMaker.New(""), lenient.Into(&wire, strictStatus...).Once(), http.StatusOK); err != nil {
		return nil, err
	}
	out := wire.response()
	if id := strings.TrimSpace(out.RequestID); id != "" && id != requestID {
		seen.Drop()

		return nil, jsonfield.Unusable(errors.New("corporate: the response is about another request"))
	}
	if err := requireField(seen, "requestId", out.RequestID); err != nil {
		return &out, err
	}
	for i := range out.Documents {
		if err := requireField(seen, fmt.Sprintf("documents[%d].status", i), string(out.Documents[i].Status)); err != nil {
			return &out, err
		}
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
//
// An empty body or any JSON value without an error is a success; another body,
// such as an HTML page, is an error that says that the operation may have been
// done.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-monoKEP/paths/~1personal~1signature~1cancel/delete
//
// A requestID that is empty, blank, or has spaces at its ends or a control
// character returns [ErrEmptyID] before the request.
func (c *Client) SignatureCancel(ctx context.Context, requestID string) error {
	if err := checkRequestID(requestID); err != nil {
		return err
	}
	u := url.URL{
		Path:     "/personal/signature/cancel",
		RawQuery: url.Values{"requestId": {requestID}}.Encode(),
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodDelete, u.RequestURI(), http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	return c.doneBy(req, c.authMaker.New(""))
}
