package installment

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/baseurl"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
)

// Standard base URLs for the three installment environments.
const (
	BaseURLSandbox    = "https://u2-demo-ext.mono.st4g3.com"
	BaseURLStage      = "https://u2-ext.mono.st4g3.com"
	BaseURLProduction = "https://u2.monobank.com.ua"
)

// HeaderStoreID is the name of the store-identifier HTTP header.
const HeaderStoreID = "store-id"

// HeaderSignature is the name of the signature HTTP header.
const HeaderSignature = "signature"

// ErrNilRequest is returned from mutating methods when body == nil.
var ErrNilRequest = errors.New("installment: request body is nil")

// ErrCallbackSignatureMismatch is returned from
// [Client.VerifyCallback] when HMAC-SHA256 of the body keyed with
// the merchant secret does not match the value of the signature
// header. Use this sentinel to distinguish a forged callback from
// other Verify failures.
var ErrCallbackSignatureMismatch = errors.New("installment: callback signature mismatch")

// ErrCallbackBadLength is returned from [Client.VerifyCallback]
// when the signature header has the wrong length (base64 of a
// 32-byte HMAC-SHA256 is always 44 characters). Splitting this
// case from [ErrCallbackSignatureMismatch] lets callers tell a
// malformed request apart from a forgery attempt — useful for
// security telemetry.
var ErrCallbackBadLength = errors.New("installment: callback signature has wrong length")

// ErrEmptyOrderID is returned when an order ID argument, or OrderID in
// [Client.ReturnOrder] and in the guarantee letter calls, is empty or only
// whitespace. That whitespace counts as empty is the SDK's own rule: such an
// ID names no order. Nothing is sent.
var ErrEmptyOrderID = errors.New("installment: order ID is empty")

// ErrEmptyStoreReturnID is returned by [Client.ReturnOrder] when
// StoreReturnID is empty or only whitespace. The spec requires at least one
// character; that whitespace counts as empty is the SDK's own rule.
// Nothing is sent.
var ErrEmptyStoreReturnID = errors.New("installment: store return ID is empty")

// ErrEmptyDate is returned by [Client.DailyReport] when the date is empty
// or only whitespace. That whitespace counts as empty is the SDK's own
// rule. Nothing is sent.
var ErrEmptyDate = errors.New("installment: date is empty")

// ErrInvalidDate is returned by [Client.DailyReport] when the date is set
// but is not a real date in the form YYYY-MM-DD, which the published spec
// asks for. Nothing is sent, and the error text does not repeat the value.
var ErrInvalidDate = errors.New("installment: date must be a real date in the form YYYY-MM-DD")

// ErrEmptyPhone is returned when a phone argument, or ClientPhone in
// [Client.CreateOrder], is empty.
var ErrEmptyPhone = errors.New("installment: phone is empty")

// ErrInvalidPhone is returned when a phone argument, or ClientPhone or
// AdditionalParams.SellerPhone in [Client.CreateOrder], is not + and 1 to
// 15 digits. Nothing is sent. The spec asks for the international format
// of ClientPhone and, for SellerPhone, gives only an example of that form.
// Two rules are the SDK's own: SellerPhone has to have the same form, and
// a phone has at most 15 digits, the maximum of an international number
// (ITU-T E.164).
var ErrInvalidPhone = errors.New("installment: phone must be + and 1 to 15 digits")

// ErrBelowMinimum is returned by [Client.CreateOrder],
// [Client.ReturnOrder], [Client.CreateQRCartWithResponse] and
// [Client.CreateQRCart] when an amount or an item count is below the
// minimum of the published spec. For NDS and ExtInitialSum of an order and
// NDS of a return, to which the spec gives no minimum, it is 0, the SDK's
// own rule. Nothing is sent. The error text names the field and its
// minimum, never its value.
var ErrBelowMinimum = errors.New("installment: value is below the minimum")

// ErrEmptyQRID is returned when a QR-code identifier argument is
// empty or only whitespace. The API requires at least one character, and an empty
// qr_id would otherwise come back as an opaque 400.
var ErrEmptyQRID = errors.New("installment: QR ID is empty")

// ErrInvalidStoreOrderID is returned by [Client.CreateOrder],
// [Client.CreateQRCartWithResponse] and [Client.CreateQRCart] when
// StoreOrderID is not what the published spec asks for. Nothing is
// sent, and the error text does not repeat the value.
//
// For an order it has 1 to 64 characters (not bytes), not only
// whitespace, which is the SDK's own rule, and is free-form otherwise.
// For a QR cart it is a UUID written as 8-4-4-4-12 hexadecimal digits with
// hyphens, in either case, and not the nil UUID (all zeros): generate a
// new one per cart and keep your own order number next to it.
var ErrInvalidStoreOrderID = errors.New("installment: invalid store_order_id")

// ErrInvalidInvoice is returned by [Client.CreateOrder] when a field of
// the invoice is not what the published spec asks for: Number is empty,
// Date is not a date in the form YYYY-MM-DD, Source is not
// [SourceInternet] or [SourceStore], or PointID is longer than 50
// characters (not bytes). A Number or a PointID of whitespace only is
// refused too, the SDK's own rule.
//
// [Client.GuaranteeLetterPDF], [Client.GuaranteeLetterData] and
// [Client.GuaranteeLetterDataV2] return it for an Invoice whose Number is
// only whitespace or whose Date is not a real YYYY-MM-DD date. Both fields
// are optional there and an empty string is left out.
//
// Nothing is sent. The error text names the field, never its value.
var ErrInvalidInvoice = errors.New("installment: invalid invoice")

// ErrInvalidPrograms is returned by [Client.CreateOrder] when
// AvailablePrograms does not have exactly one item, or that item has no
// AvailablePartsCount or one outside 3 to 25, the limits of the
// published spec. To offer several numbers of parts, list them all in
// AvailablePartsCount of the one item. Nothing is sent. The error text
// names the field, never its value.
var ErrInvalidPrograms = errors.New("installment: invalid available programs")

// ErrInvalidEDRPOUCode is returned by [Client.CreateOrder] when
// FinancialCompanyMerchantInfo.EDRPOUCode has anything but the digits 0
// to 9. An empty one is left out of the request. Nothing is sent, and
// the error text does not repeat the value.
var ErrInvalidEDRPOUCode = errors.New("installment: invalid EDRPOU code")

// ErrEmptyResultCallback is returned by [Client.CreateQRCartWithResponse]
// and [Client.CreateQRCart] when ResultCallback, which a QR cart
// requires, is empty or only whitespace. Nothing is sent.
var ErrEmptyResultCallback = errors.New("installment: result_callback of a QR cart is empty")

// ErrInvalidResultCallback is returned by [Client.CreateOrder] and
// [Client.CreateQRCartWithResponse] when ResultCallback is not an absolute URL
// with a host, has http:// on a host that is not loopback, or could be read as
// another address: it has whitespace, a backslash, userinfo, a fragment, a "."
// or ".." segment, or a host or a port that cannot exist. Nothing is sent, and
// the error does not repeat the address. [WithInsecureResultCallback] allows
// http. These are the SDK's own rules: the spec calls the field a URL and
// gives it no format.
var ErrInvalidResultCallback = errors.New("installment: result_callback is not a valid URL")

// ErrEmptyProducts is returned by [Client.CreateOrder],
// [Client.CreateQRCartWithResponse] and [Client.CreateQRCart] when the
// request has no products: the published spec requires at least one.
// Nothing is sent.
var ErrEmptyProducts = errors.New("installment: products are empty")

// ErrInvalidProductName is returned by [Client.CreateOrder],
// [Client.CreateQRCartWithResponse] and [Client.CreateQRCart] when a
// product's name is empty, only whitespace or longer than 500 characters
// (not bytes), the maximum of the published spec. Nothing is sent. The
// error text names the product by its index, never its name.
var ErrInvalidProductName = errors.New("installment: invalid product name")

// ErrInvalidProductCount is returned by [Client.CreateOrder],
// [Client.CreateQRCartWithResponse] and [Client.CreateQRCart] when a
// product's count is over 2147483647, the largest int32, which is the
// format of count in the published spec. A count below 1 is
// [ErrBelowMinimum]. Nothing is sent. The error text names the product
// by its index, never its count.
var ErrInvalidProductCount = errors.New("installment: invalid product count")

// ErrInvalidStoreID is returned by [New] when storeID has a control
// character, a line break for example, which an HTTP header cannot carry.
// The error text does not repeat the value.
var ErrInvalidStoreID = errors.New("installment: storeID has a character not allowed in an HTTP header")

// ErrInvalidBaseURL is returned by [New] when the base URL is not an
// absolute http or https URL with a host, or has a port outside
// 1..65535, user info, a query or a fragment. The error text does not repeat
// the value.
var ErrInvalidBaseURL = errors.New("installment: invalid base URL")

// ErrEmptyStoreID is returned by [New] when storeID is empty or only
// whitespace.
var ErrEmptyStoreID = errors.New("installment: storeID is empty")

// ErrEmptySecret is returned by [New] when secret is empty or only
// whitespace, and by
// [Client.VerifyCallback] on a client that has no secret because it
// was not created by [New].
var ErrEmptySecret = errors.New("installment: secret is empty")

// ErrInsecureBaseURL is returned by [WithBaseURL] / [New] when the
// configured base URL has an http:// scheme on a non-loopback host.
// The installment secret is the HMAC key for outgoing requests and
// for callback verification — over plain http anyone who captures a
// (body, signature) pair can forge subsequent callbacks. Loopback
// (localhost / 127.0.0.1 / ::1) is allowed for tests.
var ErrInsecureBaseURL = errors.New("installment: base URL must be https for non-loopback hosts")

// ErrInvalidUserAgent is returned by [New] when the application part given
// to [WithUserAgentPrefix] is empty or only spaces and tabs, or has a
// character other than a space and visible ASCII. The error text does not
// repeat the value.
var ErrInvalidUserAgent = errors.New("installment: invalid User-Agent")

// ErrResponseTooLarge is returned when the bank answered with the
// expected status but with a body longer than the client reads:
// [MaxPDFResponseBytes] for a PDF, 32 MiB for [Client.DailyReport] and
// [MaxJSONResponseBytes] for the other JSON responses. A body is never
// cut to the limit and returned. The error also wraps
// [ErrIncompleteResponse].
var ErrResponseTooLarge = errors.New("installment: response body too large")

// ErrIncompleteResponse is wrapped by every error that happens after
// the bank answered with the expected status: the body could not be
// read to the end, is empty where the API documents one, is too long,
// is neither a PDF nor a CMS-signed PDF ([Client.GuaranteeLetterPDF]),
// does not decode, or has no order_id ([Client.CreateOrder]), no id
// ([Client.CreateQRCartWithResponse]), no order_id or no state
// ([Client.OrderState], [Client.ConfirmOrder], [Client.RejectOrder]),
// another order_id ([Client.ConfirmOrder], [Client.RejectOrder]), no
// status or another one than OK ([Client.ReturnOrder]), no found
// ([Client.ValidateClient], [Client.ValidateClientLegacy]), no
// fully_paid ([Client.CheckPaid]), no field of the order at all
// ([Client.OrderData], [Client.OrderInfo]) or of the letter
// ([Client.GuaranteeLetterData], [Client.GuaranteeLetterDataV2]), no orders or
// an operation without order_id ([Client.DailyReport]), or a row without a
// readable sum ([Client.DailyReport], [Client.OrderData], [Client.OrderInfo]),
// with the other rows beside the error. A string of whitespace only
// counts as missing. The cause is wrapped too, so errors.Is also
// matches, for example, [ErrResponseTooLarge] or [ErrInvalidMoney].
//
// The status says the bank accepted the request, so this error does not
// mean that nothing happened. Its absence does not mean that either: a
// request that timed out or got a 5xx may have been carried out as well.
// The methods that change an order say what to do then, and this error of
// [Client.ConfirmOrder], [Client.RejectOrder] and [Client.ReturnOrder] says
// it in its text: read the state of the order before repeating the call. Of
// the other calls that create or cancel something it says that the
// operation may have been done. A lost answer and an [*APIError] with a
// status of 408, 5xx or 2xx, one the spec does not name, say the same.
// monobank.MayHaveBeenDone of the root package is true for all of these, and false
// for a call that only reads. An
// answer whose JSON object came whole before the connection broke is no
// error, unless it is of [Client.CreateQRCart] or [Client.CancelQRCart] and
// has an errCode, an errorCode or an errorDescription. A call that only reads is repeated after an answer that
// broke off, see [WithRetry].
//
// The text of an answer that does not decode names the field, never its
// value.
//
// [ParseCallback] wraps it too, for an incoming callback body that does
// not decode or has no order_id or no state, whitespace only included.
var ErrIncompleteResponse = errors.New("installment: incomplete response")

// MaxJSONResponseBytes caps the JSON response size for installment
// API calls, except [Client.DailyReport]. Mono's JSON envelopes for
// orders and validation are well under 100 KiB in practice; a 1 MiB
// cap keeps a malicious or glitched proxy returning gigabyte JSON
// bodies from exhausting the heap. A longer response is
// [ErrResponseTooLarge].
const MaxJSONResponseBytes = 1 << 20

// maxDailyReportResponseBytes caps the response of
// [Client.DailyReport], which grows with the store's traffic: an
// operation takes about 330 bytes, so this is about 100 000 a day.
const maxDailyReportResponseBytes = 32 << 20

// MaxPDFResponseBytes caps the PDF response size for installment
// endpoints that return application/pdf (guarantee letters,
// receipts). Guarantee letters typically run in the low MB; 50 MiB
// is the same generous ceiling that used to apply to every response
// — it is fine for binary, but is far too lax for JSON. A longer
// response is [ErrResponseTooLarge].
const MaxPDFResponseBytes = 50 << 20

// MaxResponseBytes preserved for backward compatibility — the
// per-endpoint constants above are what code should reach for
// instead.
//
// Deprecated: use [MaxJSONResponseBytes] or [MaxPDFResponseBytes].
const MaxResponseBytes = MaxPDFResponseBytes

// APIError is the server-error shape (response body
// {"message": "..."}). Message keeps the decoded field unchanged within
// the error body read limit ([MaxJSONResponseBytes]). For logging use
// Error(). For a JSON body without the field, or one that cannot be
// decoded, Message is empty, and for a body that is not JSON (a gateway
// page) it holds the first 64 bytes on one line. TraceID is the Trace-Id
// response header, the reference to give support.
//
// fmt with every verb and slog print the text of Error, and encoding/json
// writes the fields, with Message and TraceID cut as in Error. A type
// that embeds *APIError gets its Format, LogValue and MarshalJSON too, so it
// prints as the APIError alone: give it methods of its own, or keep the error
// in a named field and return it from Unwrap.
type APIError struct {
	StatusCode int
	Message    string `json:"message"`
	TraceID    string
	// RetryAfter is the wait the bank asked for in Retry-After, or without
	// it in X-Rate-Limit-Retry-After-Seconds, or 0 if it asked for none. A
	// wait longer than the maxDelay of [WithRetry] is not slept, and a call
	// that changes something is not repeated: the caller decides whether to
	// come back after it.
	RetryAfter time.Duration
	// Route is the path of the call in the API, "/api/order/state" for
	// example, without the base URL. Error does not print it.
	Route string
}

// Error implements error. It holds the status, Message and TraceID.
//
// Message and TraceID are printed so that they stay on one line and
// readable in logs: control characters, the line and paragraph separators
// U+2028 and U+2029 and characters that are not drawn (zero-width ones,
// bidirectional controls) are written as \n, \r, \t or \u{202e}, and a
// backslash as \\; other text, Ukrainian included, is printed as it is.
// Each is cut to its first 512 characters, with an ellipsis. The fields
// are neither escaped nor cut to this limit.
func (e *APIError) Error() string {
	msg := fmt.Sprintf("installment: %d", e.StatusCode)
	if e.Message != "" {
		msg += ": " + banktext.Line(e.Message)
	}
	if e.TraceID != "" {
		msg += " (trace=" + banktext.Line(e.TraceID) + ")"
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

// MarshalJSON writes the fields, with Message and TraceID cut as in Error.
func (e APIError) MarshalJSON() ([]byte, error) {
	type fields APIError // without this method
	e.Message, e.TraceID = banktext.Short(e.Message), banktext.Short(e.TraceID)

	return json.Marshal(fields(e))
}

// Option is a functional option for [New].
type Option func(*Client)

// WithBaseURL overrides the base URL (default is production). It is an
// absolute URL with a host; a path in it is put before the path of every
// request, and slashes at its end are dropped. [New] refuses anything else
// with [ErrInvalidBaseURL].
//
// SECURITY: http:// scheme on a non-loopback host is rejected at
// [New] time with [ErrInsecureBaseURL]. The installment secret is
// the HMAC key for both outgoing requests and callback verification
// — if anyone captures a (body, signature) pair over plain http they
// can forge subsequent callbacks. Loopback (localhost / 127.0.0.1 /
// ::1) is permitted for tests via httptest.
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL, c.baseURLSet = u, true } }

// WithInsecureBaseURL deliberately allows an http:// URL on a
// non-loopback host. Useful for a recorded MITM proxy or staging
// behind a VPN where https is overkill. Default false — turn on
// only if you understand the secret will travel in the clear.
//
// Option order does NOT matter — [New] validates the final base
// URL after applying every option.
func WithInsecureBaseURL(allow bool) Option {
	return func(c *Client) { c.allowInsecureBaseURL = allow }
}

// WithInsecureResultCallback deliberately allows an http:// ResultCallback on
// a non-loopback host in [Client.CreateOrder] and
// [Client.CreateQRCartWithResponse]. Useful in development, for a server
// without a certificate. It lifts only the check of the scheme: any other
// fault of the address is still [ErrInvalidResultCallback]. Default false —
// turn on only if you understand that the callbacks, with the order ids and
// states, will travel in the clear.
func WithInsecureResultCallback(allow bool) Option {
	return func(c *Client) { c.allowInsecureResultCallback = allow }
}

// WithHTTPClient installs a custom http.Client; nil keeps the default one,
// as in the other packages of the SDK. The client keeps a
// copy of h with CheckRedirect replaced, and leaves h unchanged: the
// API does not redirect, so the client does not follow redirects, and
// a 3xx answer is returned as an [*APIError].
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
// API does not redirect, so a request stops at the first answer.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// WithRetry changes the automatic retry of the calls that only read, which is
// on without this option: 3 attempts in total, the first one included, with a
// base delay of 500 ms and a maximum of 30 s, as in the shared client of the
// SDK. The spec advises repeating after a 5xx with an exponential backoff. The
// pause before a retry is what the response asks for in Retry-After, or else a
// random time between a half and the whole of baseDelay * 2^(retry-1), capped
// at maxDelay.
//
// WithRetry(1, 0, 0) turns retries off. Do that when something of your own
// already repeats requests, such as the client of [WithHTTPClient]: the
// attempts of the two layers multiply.
//
// attempts counts the first request too. 0 restores all three defaults,
// whatever the delays; a negative number turns retries off, as 1 does. A
// baseDelay or maxDelay that is not positive keeps the value set by an
// earlier WithRetry, else the default.
//
// Repeated are [Client.OrderState], [Client.OrderData], [Client.OrderInfo],
// [Client.CheckPaid], [Client.ValidateClient], [Client.ValidateClientLegacy],
// [Client.DailyReport], [Client.GuaranteeLetterPDF],
// [Client.GuaranteeLetterData] and [Client.GuaranteeLetterDataV2], after a
// 429, a 5xx but 501 and 505, and after a transport failure: a refused
// connection or a timeout, and also one that will not pass by itself, such as
// a certificate that is not trusted. Any other answer is returned as it is,
// and so is [ErrIncompleteResponse]. The calls that create or change something
// are sent once, whatever this option says.
//
// Each attempt has its own timeout (that of the client of [WithHTTPClient],
// 60 s by default), so bound the whole call with a context deadline. Without
// one it takes at most attempts * timeout + (attempts-1) * maxDelay: 240 s
// with the defaults.
//
// A pause that would last until the context's deadline or longer is not
// slept: the call returns at once, with an error that wraps both
// [context.DeadlineExceeded] and the failure of the last attempt. If the
// context ends while the call waits to retry, the error wraps that error and
// the failure in the same way.
//
// When the bank asks for a wait in Retry-After, or without it in
// X-Rate-Limit-Retry-After-Seconds, that wait is slept if it is at most
// maxDelay; a longer one ends the retries and the error is returned at once,
// with the wait in [APIError.RetryAfter]. "Retry-After: 0" or a past date
// still waits 50 ms, or maxDelay if it is shorter.
func WithRetry(attempts int, baseDelay, maxDelay time.Duration) Option {
	return func(c *Client) { c.retry = c.retry.With(attempts, baseDelay, maxDelay) }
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

// Client is the installment API client. Build one via [New].
type Client struct {
	h          *http.Client
	baseURL    string
	baseURLSet bool // by the application, for the reports
	storeID    string
	// secret is behind a pointer to a string because fmt prints such
	// a pointer as an address for every verb, also where the Client
	// is printed as a plain value without its methods.
	secret               *string
	allowInsecureBaseURL bool
	// allowInsecureResultCallback is of [WithInsecureResultCallback].
	allowInsecureResultCallback bool
	retry                       retry.Policy // of the calls that only read
	// userAgent is the header of every request. userAgentErr is why the
	// last WithUserAgentPrefix was refused, for New to return.
	userAgent    string
	userAgentErr error
}

// New returns a client with a default timeout of 60 s for one attempt,
// pointed at production. The calls that only read are repeated after a temporary
// failure (see [WithRetry]). For tests use [WithBaseURL] with [BaseURLSandbox] or
// [BaseURLStage].
//
// New returns an error when storeID is empty, only whitespace
// ([ErrEmptyStoreID]) or cannot be sent in a header ([ErrInvalidStoreID]),
// when secret is empty or only whitespace ([ErrEmptySecret]), when the
// configured base URL has an http:// scheme on a non-loopback host
// ([ErrInsecureBaseURL], opt out with [WithInsecureBaseURL]) or is not a
// plain absolute URL ([ErrInvalidBaseURL]), or when [WithUserAgentPrefix]
// was given a value that cannot be sent ([ErrInvalidUserAgent]).
//
// CAUTION: the default is production. Forgetting [WithBaseURL] in a
// test environment makes the first call hit the live API. Sandbox
// and production secrets differ, so authentication will fail on
// mismatch — but if your test code holds a production secret, a real
// operation will be performed. Always pass an explicit BaseURL in
// non-prod code.
//
//	cli, err := installment.New("test_store_with_confirm", "secret_98765432--123-123",
//	    installment.WithBaseURL(installment.BaseURLSandbox))
//	if err != nil { ... }
func New(storeID, secret string, opts ...Option) (*Client, error) {
	if isBlank(storeID) {
		return nil, ErrEmptyStoreID
	}
	if strings.ContainsFunc(storeID, notInHeader) {
		return nil, ErrInvalidStoreID
	}
	if isBlank(secret) {
		return nil, ErrEmptySecret
	}
	c := &Client{
		h:         &http.Client{Transport: transport.Default, Timeout: transport.Timeout, CheckRedirect: noRedirect},
		baseURL:   BaseURLProduction,
		storeID:   storeID,
		secret:    &secret,
		retry:     retry.Default,
		userAgent: useragent.Default(),
	}
	for _, o := range opts {
		o(c)
	}
	if isInsecureBaseURL(c.baseURL) && !c.allowInsecureBaseURL {
		return nil, fmt.Errorf("%w: got %q", ErrInsecureBaseURL, redact.URL(c.baseURL))
	}
	if problem := baseurl.Problem(c.baseURL); problem != "" {
		return nil, fmt.Errorf("%w: %s", ErrInvalidBaseURL, problem)
	}
	c.baseURL = strings.TrimRight(c.baseURL, "/")
	if c.userAgentErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidUserAgent, c.userAgentErr)
	}
	return c, nil
}

// notInHeader reports whether r is a control character that net/http refuses
// in the value of a header, which is every one except the tab.
func notInHeader(r rune) bool { return (r < ' ' && r != '\t') || r == 0x7f }

// isInsecureBaseURL reports whether u has a non-https scheme AND
// is not pointed at a loopback host. Mirrors monobank.isInsecureBaseURL
// (kept local to avoid a circular import).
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

// LogValue is the slog serializer that hides the store secret.
// Without it, `slog.Info("cli", "installment", cli)` would dump the
// raw byte slice of the secret as the field value. The base URL keeps
// only its scheme, host and port: it can carry user information.
//
// This method and the three below have value receivers, so that a copied
// Client is masked like a pointer to one. The Client has no lock or other
// state that must not be copied; if it gets one, go vet reports them.
func (c Client) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("storeID", c.storeID),
		slog.String("secret", "***"),
		slog.String("baseURL", redact.URL(c.baseURL)),
	)
}

// String returns the store id and the origin of the base URL, with the
// secret masked.
func (c Client) String() string { return redact.String(c.LogValue()) }

// GoString returns the same masked form as [Client.String].
func (c Client) GoString() string { return c.String() }

// Format prints the masked form of [Client.String] for every verb.
func (c Client) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// key returns the HMAC key: the secret of a Client built by [New], or
// [randomKey] for any other Client, including a nil one.
func (c *Client) key() []byte {
	if !c.hasSecret() {
		return randomKey()
	}

	return []byte(*c.secret)
}

// hasSecret reports whether c was built by [New], with a store secret.
func (c *Client) hasSecret() bool {
	return c != nil && c.secret != nil && *c.secret != ""
}

// randomKey is the key of a Client that has no secret. It is generated
// once per process and never leaves it, so its signatures match no
// store's secret and the bank rejects them.
var randomKey = sync.OnceValue(func() []byte {
	k := make([]byte, sha256.BlockSize)
	_, _ = rand.Read(k) // never returns an error; crashes the program if it cannot read

	return k
})

// Sign computes base64(HMAC-SHA256(body, secret)). Exported for
// tests and for verifying incoming callback requests (the signature
// in the signature header is computed the same way). To check a
// callback, use [Client.VerifyCallback] rather than comparing with Sign
// yourself: it checks the header length first and compares in constant
// time.
//
// Important: the signature covers ONLY the request body, not any
// request headers, query parameters, path, method, or timestamp.
// Mono uses this primitive both for outgoing requests (the SDK
// computes it before sending) and for incoming callbacks (the SDK
// verifies it via [Client.VerifyCallback]). No nonce or timestamp is
// documented, so two requests with identical bodies have identical
// signatures. Take a callback as a hint and read the order's state
// with [Client.OrderState] before acting on it. Deduplicating by
// (order_id, state, order_sub_state), the whole documented callback
// body, drops repeated deliveries, but it does not replace that check:
// a deduper's records can expire, and an in-memory one does not
// survive a restart.
//
// Sign needs the secret, so only a client created by [New] signs with
// it. Any other client, including a nil one or a zero value, signs with
// a random key generated once per process.
func (c *Client) Sign(body []byte) string {
	mac := hmac.New(sha256.New, c.key())
	mac.Write(body)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyCallback returns nil when HMAC-SHA256(body, secret) matches
// the value of the signature header received in an incoming
// callback. Otherwise it returns one of two sentinels:
//   - [ErrCallbackBadLength] — the header has the wrong length
//     (base64 of a 32-byte HMAC-SHA256 is always 44 characters).
//   - [ErrCallbackSignatureMismatch] — the length is right but
//     the HMAC does not match.
//
// Splitting the two cases makes it cheap to tell a malformed
// request apart from a forgery attempt in security logs and
// alerting rules. Callers that do not care about the distinction
// can either inspect both sentinels with errors.Is or fall back to
// "any non-nil err means reject".
//
// Call VerifyCallback before processing the body, otherwise
// anyone can send a fake request. Wrap the request body in
// [http.MaxBytesReader] before calling so an attacker cannot
// stream gigabytes into ReadAll. The HMAC comparison is
// constant-time via [hmac.Equal].
//
// Verification needs the secret, so only a client created by [New]
// can accept a callback. Any other client, including a nil one or a
// zero value, rejects every callback with an error that matches both
// [ErrCallbackSignatureMismatch] and [ErrEmptySecret].
func (c *Client) VerifyCallback(body []byte, signatureHeader string) error {
	// The mismatch sentinel is wrapped too, so callers that reject only
	// on the documented sentinels still reject here.
	if !c.hasSecret() {
		return fmt.Errorf("%w: %w", ErrCallbackSignatureMismatch, ErrEmptySecret)
	}
	if err := checkSignatureForm(signatureHeader); err != nil {
		return err
	}
	want := c.Sign(body)
	if !hmac.Equal([]byte(want), []byte(signatureHeader)) {
		return ErrCallbackSignatureMismatch
	}
	return nil
}

// checkSignatureForm refuses, with the error of [Client.VerifyCallback], a
// signature header that is not the base64 of an HMAC-SHA256.
func checkSignatureForm(signatureHeader string) error {
	if len(signatureHeader) != base64.StdEncoding.EncodedLen(sha256.Size) {
		return ErrCallbackBadLength
	}
	if mac, err := base64.StdEncoding.DecodeString(signatureHeader); err != nil || len(mac) != sha256.Size {
		return ErrCallbackSignatureMismatch
	}

	return nil
}

// ParseCallback decodes an installment callback body into an
// [OrderStateInfo] ({order_id, state, order_sub_state}). It is the
// typed counterpart to [Client.VerifyCallback] — verify the signature
// first, then parse. Kept a free function (no client state needed) so
// it composes with any transport.
//
// A body that does not decode, has no order_id or no state (whitespace
// only counts as none), or in which an object, at any depth, has a key twice,
// is [ErrIncompleteResponse]: which of the two values the bank meant is not
// known. An order_sub_state or a message that is not text is empty: nothing is
// guessed from it, so read the order with [Client.OrderState]. The names of the
// SDK's fields count as the same key in any letter
// case, as encoding/json matches them. The error text names the
// field, never its value.
func ParseCallback(body []byte) (*OrderStateInfo, error) {
	var out stateWire
	if err := decodeJSON(body, &out); err != nil {
		return nil, fmt.Errorf("%w: parse callback: %w", ErrIncompleteResponse, err)
	}
	path, _ := undocumented().Models.RepeatedKey(body, reflect.TypeFor[OrderStateInfo](), undoc.FoldedKeys)
	if path != "" {
		return nil, fmt.Errorf("%w: parse callback: %s", ErrIncompleteResponse, undoc.RepeatedReason(path, "repeated"))
	}
	info := out.info()
	// {} and null decode without an error and leave info empty.
	if isBlank(info.OrderID) {
		return nil, fmt.Errorf("%w: callback has no order_id", ErrIncompleteResponse)
	}
	if isBlank(string(info.State)) {
		return nil, fmt.Errorf("%w: callback has no state", ErrIncompleteResponse)
	}

	return info, nil
}

// scrubURL returns err's chain with the base URL shown by its scheme
// and host only: a base URL may carry userinfo or a path that is not
// for logs, and error text tends to end up in them. The request URL,
// as built or as http.Client shows it, becomes the masked base URL
// followed by path; the URL of a *url.Error for another request (a
// nested client in a custom transport) keeps only scheme and host. See
// [redact.Error] for what stays reachable with errors.Is and errors.As.
func (c *Client) scrubURL(err error, path string) error {
	if err == nil {
		return nil
	}
	reqURL := c.baseURL + path
	safeURL := redact.URL(c.baseURL) + path
	type replacement struct{ from, to string }
	var reps []replacement
	add := func(from, to string) {
		// Shorter strings match too much unrelated text.
		if len(from) >= 4 && from != to {
			reps = append(reps, replacement{from, to})
		}
	}
	addURL := func(raw string) {
		to := redact.URL(raw)
		if raw == reqURL {
			to = safeURL
		}
		u, perr := url.Parse(raw)
		if perr != nil {
			add(raw, to)
			return
		}
		if req, rerr := url.Parse(reqURL); rerr == nil && u.Host == req.Host && u.Path == req.Path {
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
	// At each position the longest match wins, so a full URL becomes
	// safeURL rather than having only its parts masked.
	slices.SortStableFunc(reps, func(a, b replacement) int { return cmp.Compare(len(b.from), len(a.from)) })
	pairs := make([]string, 0, 2*len(reps))
	for _, r := range reps {
		pairs = append(pairs, r.from, r.to)
	}

	return redact.Cut(redact.Error(err, strings.NewReplacer(pairs...).Replace))
}

// post sends in as a signed JSON POST and gives an answer whose status is one
// of wantStatus to read; another one is an [*APIError].
//
// A temporary failure is repeated as [WithRetry] says, unless ctx is marked
// with [noretry.With]: every method that creates or changes something marks
// it, and TestEveryWriteIsSentOnceOrRepeatable of the root package has the
// list. Of the errors of read only a body that broke off is repeated.
func (c *Client) post(ctx context.Context, path, accept string, in any, wantStatus []int, read func(*http.Response) error) error {
	body, err := reqtext.Marshal(in, "installment", nil)
	if err != nil {
		return err
	}
	policy := c.retry
	if noretry.Is(ctx) {
		policy = retry.Policy{} // one attempt
	}

	var call notsent.Call
	n := 0

	return call.End(policy.Run(ctx, func() error {
		n++

		return c.attempt(ctx, &call, path, accept, body, n, wantStatus, read)
	}))
}

// attempt is one request of post. A failure that may pass by itself is a
// [*retry.Transient].
func (c *Client) attempt(
	ctx context.Context, call *notsent.Call, path, accept string, body []byte, n int, wantStatus []int,
	read func(*http.Response) error,
) error {
	req, err := http.NewRequestWithContext(undocopt.With(ctx, nil), http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("installment: build request: %w", c.scrubURL(err, path))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set(HeaderStoreID, c.storeID)
	req.Header.Set(HeaderSignature, c.Sign(body))
	// No idempotency key, so the transport must not repeat it. That holds
	// for a read too: its repeats are counted by the policy.
	noretry.DisableReplay(req)
	resp, err := call.Do(c.h, req)
	if err != nil {
		err = noAnswer{fmt.Errorf("installment: do request: %w", c.scrubURL(err, path))}
		if ctx.Err() != nil {
			return err // the caller ended the call
		}

		return &retry.Transient{RetryAfter: retry.NoHint, Cause: err}
	}
	defer resp.Body.Close()
	seen := undocopt.From(ctx)
	c.answered(seen, resp, path, body, n)
	if slices.Contains(wantStatus, resp.StatusCode) {
		err := read(resp)
		if cut, ok := err.(*retry.Transient); ok && ctx.Err() != nil { //nolint:errorlint // made by readBody
			return cut.Cause // the caller ended the call
		}

		return err
	}

	// An error answer is JSON or a gateway page, never a PDF.
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxJSONResponseBytes))
	respBody = jsonfield.WithoutMark(respBody)
	success := resp.StatusCode >= 200 && resp.StatusCode < 300
	switch {
	case readErr == nil || success:
		err = decodeAPIError(resp, path, respBody)
		if readErr == nil && seen != nil {
			seen.Refused(respBody, false) // none of the statuses that are repeated is reported
		}
	default:
		err = fmt.Errorf("installment: read response body: %w", c.scrubURL(readErr, path))
		if unclear(resp.StatusCode) {
			err = noAnswer{err}
		}
	}
	if retry.Temporary(resp.StatusCode) {
		return &retry.Transient{RetryAfter: retry.ParseHint(resp.Header), Cause: err}
	}

	return err
}

// noAnswer is the error of an attempt whose answer was lost, wholly or, if it
// was no refusal, in part.
type noAnswer struct{ error }

func (e noAnswer) Unwrap() error { return e.error }

// unclear reports whether an answer with status, which is not the expected
// one, does not say that the bank refused the call.
func unclear(status int) bool {
	return status < 400 || status == http.StatusRequestTimeout || status >= 500
}

// doJSON performs a POST with a JSON body, signs it, checks that the status
// is one of wantStatus, and decodes the response into out. With out == nil
// the body is discarded. Every error after the expected status wraps
// [ErrIncompleteResponse].
func (c *Client) doJSON(ctx context.Context, path string, in, out any, wantStatus ...int) error {
	return c.doJSONLimit(ctx, path, in, out, MaxJSONResponseBytes, wantStatus...)
}

// doJSONLimit is doJSON with its own cap on the body of a response
// that has the expected status.
func (c *Client) doJSONLimit(ctx context.Context, path string, in, out any, limit int64, wantStatus ...int) error {
	ctx, done := watched(ctx)
	defer done()

	return c.post(ctx, path, "application/json", in, wantStatus, func(resp *http.Response) error {
		return c.readJSON(ctx, resp.Body, path, out, limit)
	})
}

// readJSON decodes the body of a response to path into out, or discards it
// when out is nil.
func (c *Client) readJSON(ctx context.Context, r io.Reader, path string, out any, limit int64) error {
	body, err := c.readResponse(r, path, limit)
	body = jsonfield.WithoutMark(body)
	if err != nil && !jsonfield.Whole(body) { // whole JSON before a break is enough
		readPart(body, out)

		return err
	}
	if err := refusal(body); err != nil {
		if out != nil {
			_ = decodeAnswer(body, out) // the id may stand beside it
		}

		return err
	}
	if out == nil {
		if err := lenient.Repeated(body, new(struct{})); err != nil {
			return fmt.Errorf("%w: decode response: %w", ErrIncompleteResponse, err)
		}

		return nil
	}
	v := bytes.TrimSpace(body)
	if len(v) == 0 {
		return errEmptyBody
	}
	if string(v) == "null" { // it would decode without an error and leave out empty
		err = errEmptyBody
	} else if err = decodeAnswer(body, out); err != nil {
		readPart(body, out)
		err = fmt.Errorf("%w: decode response: %w", ErrIncompleteResponse, err)
	}
	if seen := undocopt.From(ctx); seen != nil {
		seen.Decoded(modelOf(out, err), body, err)
	}

	return err
}

// readPart gives out what it can use of a body that is not JSON as a whole.
func readPart(body []byte, out any) {
	if part, ok := out.(interface{ readPart(body []byte) }); ok {
		part.readPart(body)
	}
}

var errEmptyBody = fmt.Errorf("%w: empty body", ErrIncompleteResponse)

// incomplete is the error of an answer that lacks the field at path, in words:
// "no order_id". seen gives the warn.
func incomplete(seen *undocopt.Answer, path, missing string) error {
	return seen.Missing(path, fmt.Errorf("%w: %s", ErrIncompleteResponse, missing))
}

// refusal is the error of an answer with an errCode, an errorCode or an
// errorDescription, whatever stands beside it, nil for any other.
func refusal(body []byte) error {
	if said := lenient.ReadFailure(body).String(); said != "" {
		return errCodeError(said)
	}

	return nil
}

// errCodeError is the error of [refusal]: what the answer says, see
// [lenient.Failure.String]. The call has decoded into its model what stands
// beside it.
type errCodeError string

func (said errCodeError) Error() string {
	return ErrIncompleteResponse.Error() + ": the answer has " + string(said)
}

func (errCodeError) Unwrap() error { return ErrIncompleteResponse }

// readResponse reads the body of a response to path that has the
// expected status, so its errors wrap [ErrIncompleteResponse]. It reads
// one byte more than limit to tell a body of exactly limit bytes from a
// longer one, which a bare io.LimitReader would return cut short. The error of
// a body that broke off is a [*retry.Transient], beside the part that came.
func (c *Client) readResponse(r io.Reader, path string, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return b, &retry.Transient{
			RetryAfter: retry.NoHint,
			Cause:      fmt.Errorf("%w: read response body: %w", ErrIncompleteResponse, c.scrubURL(err, path)),
		}
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: %w: more than %d bytes", ErrIncompleteResponse, ErrResponseTooLarge, limit)
	}

	return b, nil
}

// signedDataOID is the DER encoding of 1.2.840.113549.1.7.2, the content
// type of CMS SignedData (RFC 5652, section 5.1).
var signedDataOID = []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x07, 0x02}

// looksLikeLetter reports whether body begins like a PDF or like a CMS
// SignedData envelope, which is how the bank sends a signed PDF. The
// envelope is a SEQUENCE (0x30) with the content type as its first
// element, so the OID comes right after a tag and a length.
func looksLikeLetter(body []byte) bool {
	if bytes.HasPrefix(body, []byte("%PDF")) {
		return true
	}

	return len(body) > 0 && body[0] == 0x30 &&
		bytes.Contains(body[:min(len(body), 20)], signedDataOID)
}

// doPDF performs a POST with a JSON body and returns the raw
// response body: a PDF or a CMS-signed PDF. PDFs (guarantee letters,
// receipts) can run into a few MB legitimately, so this path uses the
// larger [MaxPDFResponseBytes] cap rather than the JSON cap.
func (c *Client) doPDF(ctx context.Context, path string, in any) ([]byte, error) {
	var pdf []byte
	ctx, done := watched(ctx)
	defer done()
	// An error is JSON.
	err := c.post(ctx, path, "application/pdf, application/json", in, []int{http.StatusOK}, func(resp *http.Response) error {
		body, err := c.readResponse(resp.Body, path, MaxPDFResponseBytes)
		if err != nil {
			return err
		}
		if len(body) == 0 {
			return fmt.Errorf("%w: empty body", ErrIncompleteResponse)
		}
		if err := refusal(jsonfield.WithoutMark(body)); err != nil {
			return err
		}
		// A proxy or a gateway can answer 200 with a page of its own.
		if !looksLikeLetter(body) {
			return fmt.Errorf("%w: body is neither a PDF nor CMS SignedData (Content-Type %q)",
				ErrIncompleteResponse, resp.Header.Get("Content-Type"))
		}
		pdf = body

		return nil
	})

	return pdf, err
}

const apiErrorSnippetBytes = 64

// decodeAPIError keeps only the documented "message" of a JSON error
// body: anything else in it can be request data the server echoed
// back. A body that is not JSON (a gateway or proxy page) is reduced
// to a short single-line snippet.
func decodeAPIError(resp *http.Response, path string, body []byte) error {
	e := &APIError{
		StatusCode: resp.StatusCode, TraceID: resp.Header.Get("Trace-Id"),
		RetryAfter: max(retry.ParseHint(resp.Header), 0), Route: path,
	}
	if !looksLikeJSON(body) {
		e.Message = redact.Snippet(body, apiErrorSnippetBytes)

		return e
	}
	var parsed struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return e
	}
	e.Message = parsed.Message

	return e
}

// looksLikeJSON reports whether body is JSON or begins like JSON. That
// it decodes is not the test: a body cut short by a proxy or by the
// read limit does not, and still holds the fields it echoes.
func looksLikeJSON(body []byte) bool {
	b := bytes.TrimLeft(body, "\ufeff \t\r\n") // also behind marks that are no JSON
	if len(b) == 0 {
		return false
	}
	switch b[0] {
	case '{', '[', '"':
		return true
	}

	return json.Valid(b)
}
