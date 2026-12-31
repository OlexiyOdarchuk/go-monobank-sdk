package acquiring

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// ErrCode is the machine-readable error identifier the acquiring API
// returns in the `errCode` field of a 4xx/5xx body, alongside a
// human-readable `errText`. Mono documents a small, stable set of
// these; branch on the [Code*] constants rather than on errText
// (which is free-form and localized).
type ErrCode string

// Documented acquiring error codes, grouped by the HTTP status the
// docs list them under (every endpoint page of
// monobank.ua/api-docs/acquiring carries the same table). The list is
// intentionally open — an unknown code is kept in [APIError.Code]
// (up to its length limit) rather than being dropped.
const (
	// 400 — the request is invalid.
	CodeBadRequest ErrCode = "BAD_REQUEST"
	// CodeBadRequest1001 is documented with the same meaning as
	// BAD_REQUEST. On /subscription/remove the docs also use it for
	// "a payment has already been made for this subscriptionId".
	CodeBadRequest1001 ErrCode = "1001"
	// CodeInvalidMerchantPaymInfo: an invalid value inside
	// merchantPaymInfo (invoice create, token payments, payment
	// by card details).
	CodeInvalidMerchantPaymInfo ErrCode = "INVALID_MERCHANT_PAYM_INFO"
	// CodeOrderInProgress: the amount set on a QR cash desk is already
	// being paid, so it cannot be reset.
	CodeOrderInProgress ErrCode = "ORDER_IN_PROGRESS"
	// CodeHoldInvoiceNotFinalized: the invoice was created with
	// paymentType=hold and paid but not finalized yet; returned when
	// asking for extended details of a successful payment.
	CodeHoldInvoiceNotFinalized ErrCode = "HOLD_INVOICE_NOT_FINALIZED"
	// CodeWrongCancelAmount: a cancel carried a wrong amount, or the
	// payment has already been cancelled. It does not tell which, so it does
	// not prove that the money was returned: see CancelList of
	// [Client.InvoiceStatus].
	CodeWrongCancelAmount ErrCode = "WRONG_CANCEL_AMOUNT"
	// CodeTokenNotFound: the card token given in the request was not
	// found.
	CodeTokenNotFound ErrCode = "TOKEN_NOT_FOUND"

	// 403 — invalid X-Token.
	CodeForbidden ErrCode = "FORBIDDEN"

	// 404 — a lookup by one of the request parameters found nothing.
	CodeNotFound ErrCode = "NOT_FOUND"
	// CodeNotFound1004 is documented with the same meaning as
	// NOT_FOUND.
	CodeNotFound1004 ErrCode = "1004"

	// 405 — wrong HTTP method.
	CodeMethodNotAllowed ErrCode = "METHOD_NOT_ALLOWED"

	// 429 — too many requests.
	CodeTooManyRequests ErrCode = "TMR"

	// 500 — unexpected server-side failure.
	CodeInternalError ErrCode = "INTERNAL_ERROR"
	// CodeCancelNotAvailable: the payment cannot be cancelled;
	// returned by cancel requests.
	CodeCancelNotAvailable ErrCode = "CANCEL_NOT_AVAILABLE"

	// CodeExternalError appears only in the Google Pay guide's error
	// table (sample errText "mdes.decrypt 500"), without an HTTP
	// status, so no Is* predicate covers it.
	CodeExternalError ErrCode = "EXTERNAL_ERROR"
)

// APIError is the typed view of an acquiring error response. The
// base [monobank.Client] surfaces every non-2xx as
// *[monobank.APIError], which has the `errCode` in its ErrorCode and the
// `errText` in its ErrorDescription. [AsAPIError] gives them their types and
// predicates: it pulls the underlying *monobank.APIError out of an
// error chain and parses its body into this richer type.
//
// APIError wraps the underlying transport error, so
// errors.Is(err, monobank.ErrNotFound) and errors.As(err,
// &monobank.APIError{...}) keep working on a value returned from
// [AsAPIError].
type APIError struct {
	// StatusCode is the HTTP status of the response.
	StatusCode int
	// Code is the parsed `errCode`. Empty when the body did not carry
	// one (for example a bare gateway 502 with an HTML body). A number
	// is kept as the text it was written with; a value of any other
	// type leaves Code empty and does not affect Text.
	//
	// As in [monobank.APIError.ErrorCode], a code longer than 512
	// characters (not bytes) is cut to its first 512, and the name of the
	// field matches in any letter case (ERRCODE too). A number keeps its
	// spelling (1e3), where monobank-rs normalizes it.
	Code ErrCode
	// Text is the parsed `errText` (human-readable, possibly
	// localized). Empty when absent or not a string, and that does not
	// affect Code.
	Text string

	// base is the underlying transport error this was derived from.
	// Preserved for Unwrap so the monobank sentinels still match.
	base *monobank.APIError
}

// Error implements error. It holds the status, Code and Text, or without
// a Code the text of the underlying *[monobank.APIError]. Code and Text
// are printed with the escapes [monobank.APIError] describes, so that the
// text stays on one line and readable in logs, and Text is cut to its
// first 512 characters; the fields are not escaped, and the Text field
// is not cut to this limit.
func (e *APIError) Error() string {
	code := banktext.Escape(string(e.Code))
	switch {
	case e.Code != "" && e.Text != "":
		return fmt.Sprintf("acquiring: HTTP %d %s: %s", e.StatusCode, code, banktext.Line(e.Text))
	case e.Code != "":
		return fmt.Sprintf("acquiring: HTTP %d %s", e.StatusCode, code)
	case e.base != nil:
		return e.base.Error()
	default:
		return fmt.Sprintf("acquiring: HTTP %d", e.StatusCode)
	}
}

// LogValue implements [slog.LogValuer] with the text of Error.
func (e APIError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// Format prints the text of Error for every verb, %#v included.
func (e APIError) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// Unwrap exposes the underlying *[monobank.APIError] so the standard
// sentinels (monobank.ErrUnauthorized, ErrNotFound,
// ErrTooManyRequests, ...) still match via errors.Is on a value
// returned by [AsAPIError].
func (e *APIError) Unwrap() error {
	if e.base == nil {
		return nil
	}
	return e.base
}

// errCodeBody is the acquiring error shape. The spec types errCode as a
// string; [lenient.Field] keeps the body readable when it is not, and of a
// repeated one the last that is filled.
type errCodeBody struct {
	ErrCode lenient.Field `json:"errCode"`
	ErrText string        `json:"errText"`
}

// isTypeMismatch reports whether err from encoding/json is a field of an
// unexpected type. Only then did the decoder read the rest of the body
// and leave a partial result worth keeping; a body that is not valid
// JSON is rejected before anything is decoded.
func isTypeMismatch(err error) bool {
	var typeErr *json.UnmarshalTypeError

	return errors.As(err, &typeErr)
}

// AsAPIError extracts a typed acquiring [APIError] from an error
// chain. It returns ok=false for nil and for errors that are not a
// monobank transport error (for example a context cancellation or a
// local marshal failure), so callers can cleanly distinguish a
// server-side rejection from a client-side problem:
//
//	if apiErr, ok := acquiring.AsAPIError(err); ok {
//	    switch apiErr.Code {
//	    case acquiring.CodeNotFound:     // invoice gone
//	    case acquiring.CodeTooManyRequests: // back off; for a write see IsTooManyRequests
//	    }
//	}
//
// When the underlying body has no parseable errCode (an empty body,
// HTML, or the personal-style errorDescription), ok is still true: Code
// is empty and StatusCode carries the signal. Text is then the
// errorDescription if the body has one, otherwise empty.
//
// A field of an unexpected type does not cost the caller the other one:
// a number errCode is kept as the text it was written with, and an
// errCode or errText of any other type leaves only that field empty.
func AsAPIError(err error) (*APIError, bool) {
	if err == nil {
		return nil, false
	}
	var base *monobank.APIError
	if !errors.As(err, &base) {
		return nil, false
	}
	out := &APIError{StatusCode: base.StatusCode, base: base}
	var body errCodeBody
	if err := json.Unmarshal(jsonfield.WithoutMark(base.Body), &body); err == nil || isTypeMismatch(err) {
		if body.ErrCode.Text != "" {
			out.Code = ErrCode(banktext.Code(body.ErrCode.Text))
		}
		out.Text = body.ErrText
	}
	// A body with errorDescription instead of errText: use it as the
	// text.
	if strings.TrimSpace(out.Text) == "" {
		out.Text = base.ErrorDescription
	}
	return out, true
}

// Code returns the acquiring [ErrCode] carried by err, or "" when
// err is not an acquiring API error or carried no code. A small
// convenience over [AsAPIError] for switch statements.
func Code(err error) ErrCode {
	if e, ok := AsAPIError(err); ok {
		return e.Code
	}
	return ""
}

// Documented codes per HTTP status, used by the Is* predicates.
var (
	badRequestCodes = []ErrCode{
		CodeBadRequest, CodeBadRequest1001, CodeInvalidMerchantPaymInfo,
		CodeOrderInProgress, CodeHoldInvoiceNotFinalized,
		CodeWrongCancelAmount, CodeTokenNotFound,
	}
	notFoundCodes      = []ErrCode{CodeNotFound, CodeNotFound1004}
	internalErrorCodes = []ErrCode{CodeInternalError, CodeCancelNotAvailable}
)

// is reports whether err is an acquiring API error with the given
// HTTP status OR one of the codes the docs list under that status.
// The status alone is enough: each documented status carries several
// codes (a 404 may say NOT_FOUND or 1004), so matching a single code
// would miss documented responses. The code side catches a documented
// code on an unexpected status.
func is(err error, status int, codes ...ErrCode) bool {
	e, ok := AsAPIError(err)
	if !ok {
		return false
	}
	if e.StatusCode == status {
		return true
	}
	for _, c := range codes {
		if e.Code == c {
			return true
		}
	}

	return false
}

// IsBadRequest reports whether err is a 400 from the acquiring API, or
// carries one of the codes documented for 400: BAD_REQUEST, 1001,
// INVALID_MERCHANT_PAYM_INFO, ORDER_IN_PROGRESS,
// HOLD_INVOICE_NOT_FINALIZED, WRONG_CANCEL_AMOUNT, TOKEN_NOT_FOUND.
// Use [Code] to tell them apart.
func IsBadRequest(err error) bool {
	return is(err, http.StatusBadRequest, badRequestCodes...)
}

// IsForbidden reports whether err is a 403 / FORBIDDEN (the docs
// describe it as an invalid X-Token).
func IsForbidden(err error) bool {
	return is(err, http.StatusForbidden, CodeForbidden)
}

// IsNotFound reports whether err is a 404, or carries NOT_FOUND or
// 1004 (unknown invoiceId, qrId, subscriptionId, ...).
func IsNotFound(err error) bool {
	return is(err, http.StatusNotFound, notFoundCodes...)
}

// IsTooManyRequests reports whether err is a 429, or carries TMR with any
// status. The docs give TMR only under 429; the bank also sends it with
// other statuses on the jar endpoints, and the SDK treats the code as the
// rate limit signal at any status, as monobank-rs does. The sentinel
// [monobank.ErrTooManyRequests] goes by the status alone. The caller
// should back off and retry later: the SDK already retries a 429 of a
// request that is safe to repeat, but not TMR with a status such as 400.
// That is for a read and for a refused request: after a 200, a 408 or a 5xx of
// a write the call may have been done, so do not repeat it and read the state
// first, for an invoice with [Client.InvoiceStatus].
func IsTooManyRequests(err error) bool {
	return is(err, http.StatusTooManyRequests, CodeTooManyRequests)
}

// IsInternalError reports whether err is a 500, or carries
// INTERNAL_ERROR or CANCEL_NOT_AVAILABLE. A 500 with INTERNAL_ERROR is
// generally safe to retry for an idempotent read; CANCEL_NOT_AVAILABLE
// means the cancel itself is not possible, so retrying will not help. After any
// other 5xx of a write the call may have been done: do not repeat it, read the
// state first, as for [IsTooManyRequests].
func IsInternalError(err error) bool {
	return is(err, http.StatusInternalServerError, internalErrorCodes...)
}
