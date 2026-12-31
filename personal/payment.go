package personal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/limitkey"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// ErrInvalidPaymentAmount means the amount is below 100 kopiykas or
// a currency other than UAH was specified. No request was sent.
var ErrInvalidPaymentAmount = errors.New("personal: payment requires at least 100 kopiykas in UAH")

// ErrInvalidExternalID is returned by [Client.CreatePayment] when
// ExternalID is longer than 50 characters or not UTF-8. No request was sent.
var ErrInvalidExternalID = errors.New("personal: externalId is longer than 50 characters")

// ErrInvalidReceiver is returned by [Client.CreatePayment] when Receiver
// does not have the form the spec gives, or has text that is not UTF-8;
// [PaymentReceiver] lists the rules.
// No request was sent. The error text names the field, not its value.
var ErrInvalidReceiver = errors.New("personal: invalid payment receiver")

// ErrInvalidPurpose is returned by [Client.CreatePayment] when Purpose is
// blank, has fewer than 3 or more than 420 characters or is not UTF-8. No
// request was sent.
var ErrInvalidPurpose = errors.New("personal: purpose must have 3 to 420 characters and not be blank")

// ErrInvalidCallback is returned by [Client.CreatePayment] when a
// non-empty CallbackURL cannot be parsed, is not an absolute http(s) URL
// with a host, contains whitespace, userinfo, a fragment, or a host or port
// that cannot be, may be read as another address (see [Client.SetWebHook]),
// or is longer than 2000 characters. No request was sent.
// The error text does not contain the address.
var ErrInvalidCallback = errors.New("personal: invalid payment callback address")

// ErrInsecureCallback is returned by [Client.CreatePayment] when
// CallbackURL is http:// on a host that is not loopback. No request was
// sent. The error text does not contain the address.
var ErrInsecureCallback = errors.New("personal: payment callback address must be https for non-loopback hosts")

// ErrEmptyID is returned for an empty or blank identifier: the ExternalID
// of [Client.CreatePayment], the payment ID of [Client.PaymentStatus] and
// [Client.CancelPayment], and the account ID of [Client.Transactions],
// [Client.TransactionsRange] and [Client.TransactionsRangeIter]; the text of
// that error ends with ": accountID". [Client.CreatePayment] also returns it
// for a nonempty Account containing only whitespace; an empty Account lets
// the bank choose a card. So it is for any of these ids that is not UTF-8,
// but for ExternalID see [ErrInvalidExternalID]. No request was sent.
var ErrEmptyID = errors.New("personal: empty identifier")

// Limits of the create request, from the spec.
const (
	minPaymentAmount    = 100 // kopiykas
	maxExternalIDLength = 50
	maxCallbackLength   = 2000
	minPurposeLength    = 3
	maxPurposeLength    = 420
)

// PaymentReceiverType identifies the recipient details to send.
type PaymentReceiverType string

const (
	PaymentReceiverIBAN  PaymentReceiverType = "iban"
	PaymentReceiverCard  PaymentReceiverType = "card"
	PaymentReceiverPhone PaymentReceiverType = "phone"
)

// PaymentReceiver is the destination of a personal payment. Supply only
// the details for Type. Name and Code are optional for an IBAN destination
// and must match the company's records if supplied.
//
// [Client.CreatePayment] sends the values as they are and refuses with
// [ErrInvalidReceiver] what the spec rules out: another Type, details of
// another Type beside the right ones, and a value of another form:
//
//   - IBAN: UA and 27 digits (the check digits are left to the bank)
//   - Code: up to 20 digits
//   - Card: 13 to 19 digits, the last one the Luhn check digit
//   - Phone: 0XXXXXXXXX or 380XXXXXXXXX
type PaymentReceiver struct {
	Type  PaymentReceiverType `json:"type"`
	IBAN  string              `json:"iban,omitempty"`
	Name  string              `json:"name,omitempty"`
	Code  string              `json:"code,omitempty"`
	Card  string              `json:"card,omitempty"`
	Phone string              `json:"phone,omitempty"`
}

// PaymentCreateRequest asks the bank to send a confirmation prompt.
// ExternalID is your unique payment identifier of at most 50 characters;
// the bank refuses a repeated one from the same client for 24 hours
// ("протягом 24 годин відхиляється"). An empty or blank ExternalID returns
// [ErrEmptyID].
type PaymentCreateRequest struct {
	ExternalID string          `json:"externalId"`
	Receiver   PaymentReceiver `json:"receiver"`
	Amount     money.Money     `json:"amount"`
	// Currency defaults to Amount.Code, then to the bank's default UAH.
	Currency currency.Code `json:"ccy,omitempty"`
	// Purpose is required and must have 3 to 420 characters, or 6 to 420
	// when paying from a fop account, which only the bank can check. One of
	// whitespace only is refused as well.
	Purpose string `json:"purpose"`
	// CallbackURL receives the final PaymentStatus as a POST; see
	// [Client.CreatePayment] on how to treat it. It must be https, or
	// http on localhost or a loopback IP, without userinfo, a fragment or
	// whitespace, at most 2000 characters, and not one that may be read as
	// another address (see [Client.SetWebHook]). When it is empty, the bank
	// uses the token's statement webhook if one is set.
	CallbackURL string `json:"callbackUrl,omitempty"`
	// Account is the AccountID from [Client.ClientInfo] to debit. It must
	// be a UAH account of type black, white, platinum, iron or fop. If
	// empty, the bank chooses a card in order of priority (iron, platinum,
	// black). A payment from a fop account requires [PaymentReceiverCard]
	// and the payer's own black, white, platinum or iron card.
	Account string `json:"account,omitempty"`
}

// PaymentState is a payment's status. A bank may add new states.
type PaymentState string

const (
	PaymentAwaitingConfirmation PaymentState = "awaiting_confirmation"
	PaymentConfirmed            PaymentState = "confirmed"
	PaymentProcessing           PaymentState = "processing"
	PaymentSuccess              PaymentState = "success"
	PaymentPartiallyCompleted   PaymentState = "partially_completed"
	PaymentFailed               PaymentState = "failed"
	PaymentDeclined             PaymentState = "declined"
	PaymentExpired              PaymentState = "expired"
	PaymentCancelled            PaymentState = "cancelled"
)

// PaymentCardType identifies the source of funds in the creation response.
type PaymentCardType string

const (
	PaymentCardIron     PaymentCardType = "iron"
	PaymentCardPlatinum PaymentCardType = "platinum"
	PaymentCardPersonal PaymentCardType = "personal"
	PaymentCardWhite    PaymentCardType = "white"
	PaymentCardFOP      PaymentCardType = "fop"
	PaymentCardOther    PaymentCardType = "other"
)

// PaymentPayer describes the account the bank will debit.
type PaymentPayer struct {
	MaskedPAN string          `json:"maskedPan"`
	Type      PaymentCardType `json:"type"`
}

// PaymentReceiverInfo is the recipient as shown on creation.
type PaymentReceiverInfo struct {
	// MaskedName is the recipient's shortened name for a card or a phone,
	// and the company's name for an IBAN. For a payment from a fop account
	// to the payer's own card it is the name of that card and its last 4
	// digits.
	MaskedName string `json:"maskedName"`
}

// PaymentCreateResponse describes a payment awaiting confirmation.
// ExpiresAt is the deadline for the client to confirm it in the app.
//
// A field that is absent, null or of an unexpected JSON type is left at its
// zero value, Status included, so that it cannot cost the caller the
// PaymentID. A PaymentID that comes as a number is kept as written.
type PaymentCreateResponse struct {
	PaymentID string              `json:"paymentId"`
	Status    PaymentState        `json:"status"`
	ExpiresAt time.Time           `json:"expiresAt"`
	Payer     PaymentPayer        `json:"payer"`
	Receiver  PaymentReceiverInfo `json:"receiver"`
}

// PaymentLegState is the state of one card debit.
type PaymentLegState string

const (
	PaymentLegPlanned    PaymentLegState = "planned"
	PaymentLegProcessing PaymentLegState = "processing"
	PaymentLegSuccess    PaymentLegState = "success"
	PaymentLegFailed     PaymentLegState = "failed"
)

// PaymentLeg is the part of the payment charged to one card.
type PaymentLeg struct {
	MaskedPAN string          `json:"maskedPan"`
	Amount    money.Money     `json:"amount"`
	Status    PaymentLegState `json:"status"`
}

// PaymentLegs is a slice of [PaymentLeg].
type PaymentLegs []PaymentLeg

// PaymentStatusReceiver is the recipient in a payment status or callback.
type PaymentStatusReceiver struct {
	Type       PaymentReceiverType `json:"type"`
	Masked     string              `json:"masked"`
	MaskedName string              `json:"maskedName"`
}

// PaymentStatus is returned by [Client.PaymentStatus] and [Client.CancelPayment].
// It is also the body of a final payment callback.
//
// Only Status is decoded strictly. A PaymentID that comes as a number is
// kept as written. Another field that is absent, null or of an unexpected
// JSON type is left at its zero value. So
// an Amount of 0 means that the amount is not known: a payment has at least
// 100 kopiykas. Without a currency its Code is 0 too, and a number that is not
// 1 to 999 is no currency.
type PaymentStatus struct {
	PaymentID  string                `json:"paymentId"`
	ExternalID string                `json:"externalId"`
	Status     PaymentState          `json:"status"`
	Amount     money.Money           `json:"amount"`
	Currency   currency.Code         `json:"ccy"`
	Purpose    string                `json:"purpose"`
	Receiver   PaymentStatusReceiver `json:"receiver"`
	Legs       PaymentLegs           `json:"legs"`
	ExpiresAt  time.Time             `json:"expiresAt"`
	Modified   time.Time             `json:"modified"`
}

// optional decodes a field the caller can do without: a value that does
// not fit T leaves V at its zero value and is not an error.
type optional[T any] struct{ V T }

func (o *optional[T]) UnmarshalJSON(data []byte) error {
	var v T
	if json.Unmarshal(data, &v) == nil {
		o.V = v
	}

	return nil
}

// ReadsAs says which type a report of undocumented behaviour gives.
func (*optional[T]) ReadsAs() reflect.Type { return reflect.TypeFor[T]() }

// paymentCreateWire is the JSON of a [PaymentCreateResponse].
type paymentCreateWire struct {
	PaymentID lenient.Text           `json:"paymentId"`
	Status    optional[PaymentState] `json:"status"`
	ExpiresAt optional[time.Time]    `json:"expiresAt"`
	Payer     optional[struct {
		MaskedPAN optional[string]          `json:"maskedPan"`
		Type      optional[PaymentCardType] `json:"type"`
	}] `json:"payer"`
	Receiver optional[struct {
		MaskedName optional[string] `json:"maskedName"`
	}] `json:"receiver"`
}

// paymentStatusWire is the JSON of a [PaymentStatus].
type paymentStatusWire struct {
	PaymentID  lenient.Text          `json:"paymentId"`
	ExternalID optional[string]      `json:"externalId"`
	Status     PaymentState          `json:"status"`
	Amount     optional[money.Money] `json:"amount"`
	Currency   optional[ccy.Code]    `json:"ccy"`
	Purpose    optional[string]      `json:"purpose"`
	Receiver   optional[struct {
		Type       optional[PaymentReceiverType] `json:"type"`
		Masked     optional[string]              `json:"masked"`
		MaskedName optional[string]              `json:"maskedName"`
	}] `json:"receiver"`
	Legs      optional[[]optional[paymentLegWire]] `json:"legs"`
	ExpiresAt optional[time.Time]                  `json:"expiresAt"`
	Modified  optional[time.Time]                  `json:"modified"`
}

type paymentLegWire struct {
	MaskedPAN optional[string]          `json:"maskedPan"`
	Amount    optional[money.Money]     `json:"amount"`
	Status    optional[PaymentLegState] `json:"status"`
}

// UnmarshalJSON decodes PaymentCreateResponse; see the type on which
// fields may be missing or malformed.
func (p *PaymentCreateResponse) UnmarshalJSON(data []byte) error {
	var w paymentCreateWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*p = PaymentCreateResponse{
		PaymentID: string(w.PaymentID),
		Status:    w.Status.V,
		ExpiresAt: w.ExpiresAt.V,
		Payer:     PaymentPayer{MaskedPAN: w.Payer.V.MaskedPAN.V, Type: w.Payer.V.Type.V},
		Receiver:  PaymentReceiverInfo{MaskedName: w.Receiver.V.MaskedName.V},
	}

	return nil
}

// UnmarshalJSON decodes PaymentStatus and applies the payment currency
// to the total and to every card debit; see the type on which fields may
// be missing or malformed.
func (p *PaymentStatus) UnmarshalJSON(data []byte) error {
	var w paymentStatusWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	code := currency.Code(w.Currency.V)
	*p = PaymentStatus{
		PaymentID:  string(w.PaymentID),
		ExternalID: w.ExternalID.V,
		Status:     w.Status,
		Amount:     money.New(w.Amount.V.Minor, code),
		Currency:   code,
		Purpose:    w.Purpose.V,
		Receiver: PaymentStatusReceiver{
			Type:       w.Receiver.V.Type.V,
			Masked:     w.Receiver.V.Masked.V,
			MaskedName: w.Receiver.V.MaskedName.V,
		},
		ExpiresAt: w.ExpiresAt.V,
		Modified:  w.Modified.V,
	}
	if w.Legs.V != nil {
		p.Legs = make(PaymentLegs, len(w.Legs.V))
	}
	for i, l := range w.Legs.V {
		p.Legs[i] = PaymentLeg{
			MaskedPAN: l.V.MaskedPAN.V,
			Amount:    money.New(l.V.Amount.V.Minor, code),
			Status:    l.V.Status.V,
		}
	}

	return nil
}

// CreatePayment asks the bank to create a payment and prompt the client
// for confirmation. Enable payments for the token at https://api.monobank.ua/
// first. Creation does not mean the money has been transferred.
//
// [ErrInvalidPaymentAmount], [ErrInvalidExternalID], [ErrInvalidReceiver],
// [ErrInvalidPurpose], [ErrInvalidCallback] and [ErrInsecureCallback] are
// returned before anything is sent. An empty or blank ExternalID returns
// [ErrEmptyID], and so does a nonempty Account containing only whitespace.
// The bank validates the account and whether the recipient exists, and
// applies the restrictions on payments from a fop account. The SDK does not
// fetch [Client.ClientInfo] to determine the account type.
//
// The request is sent once, without the client's automatic retries, and
// [monobank.WithUnsafeRetries] does not turn them back on. An
// [*monobank.APIError] with a 4xx status other than 408 means the
// bank refused this request. After any other error, a timeout, a 5xx or an
// answer that cannot be decoded included, the payment may have been
// created ([monobank.MayHaveBeenDone]). Repeating the call with the same
// ExternalID is then safe: the bank refuses a repeated externalId of the same
// client for 24 hours ("Повторний externalId того самого клієнта протягом 24
// годин відхиляється"), so there is no second payment within that time. The
// refusal is a 400 with "duplicate externalId", or possibly one saying that a
// payment already awaits confirmation, which the spec lists under 400 too
// ("вже є платіж, що очікує підтвердження").
//
// A 4xx on a repeat refuses only the repeat: the earlier request may
// have created the payment. Do not switch to a new ExternalID because of
// it, since a new ExternalID can make a second payment. The refusal
// carries no paymentId (the spec shows only errorDescription); the
// callback does, next to your externalId.
//
// A 200 without a paymentId is such an error too: it says that the outcome
// is unknown and wraps [monobank.ErrEmptyResponse], and the response beside
// it holds the fields that could be read.
//
// The request is sent once only through the SDK's client and transport; a
// RoundTripper of yours that replaces the body or sets GetBody, or a retry
// layer of your own (a retrying round tripper, [monobank.WithHTTPDoer]), can
// send it again.
//
// Store the PaymentID of the response. The bank POSTs the final status
// to CallbackURL with the same body as [PaymentStatus], but the spec
// documents no signature for that request. Treat it as a hint and
// confirm the result with [Client.PaymentStatus] and the stored
// PaymentID. Without CallbackURL the bank sends the final status to the
// token's statement webhook, if one is set ([Client.SetWebHook]). That
// body is a payment status as well, not a statement event: it has no
// "type" field, so [webhook.Parse] returns [webhook.ErrUnknownType]. A
// [webhook.Handler] passes a signed one to its OnPayment, but answers 401
// to one without a valid X-Sign; the spec does not say whether the bank
// signs it. Repeated
// answers other than 200 may make the bank switch the statement webhook
// off, so give payments a CallbackURL of their own.
//
// An answer with an errCode, an errorCode or an errorDescription that is not
// blank is an error. If it has the paymentId too, the result comes
// with the error: something may have been created.
//
// https://api.monobank.ua/docs/index.html#tag/Platezhi-kliyenta/paths/~1personal~1payment~1create/post
//
// [webhook.Parse]: https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook#Parse
// [webhook.ErrUnknownType]:
// https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook#ErrUnknownType
// [webhook.Handler]:
// https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook#Handler
func (c *Client) CreatePayment(ctx context.Context, p PaymentCreateRequest) (*PaymentCreateResponse, error) {
	if p.Currency == 0 {
		p.Currency = p.Amount.Code
	}
	if p.Amount.Minor < minPaymentAmount || (p.Currency != 0 && p.Currency != currency.UAH) || (p.Amount.Code != 0 && p.Amount.Code != p.Currency) {
		return nil, ErrInvalidPaymentAmount
	}
	if p.Account != "" && strings.TrimSpace(p.Account) == "" {
		return nil, errEmptyAccountID
	}
	if utf8.RuneCountInString(p.ExternalID) > maxExternalIDLength {
		return nil, ErrInvalidExternalID
	}
	if strings.TrimSpace(p.ExternalID) == "" {
		return nil, fmt.Errorf("%w: ExternalID", ErrEmptyID)
	}
	if err := checkReceiver(p.Receiver); err != nil {
		return nil, err
	}
	if n := utf8.RuneCountInString(p.Purpose); n < minPurposeLength || n > maxPurposeLength || strings.TrimSpace(p.Purpose) == "" {
		return nil, ErrInvalidPurpose
	}
	if utf8.RuneCountInString(p.CallbackURL) > maxCallbackLength {
		return nil, fmt.Errorf("%w: it is longer than %d characters", ErrInvalidCallback, maxCallbackLength)
	}
	if err := webhookurl.Check(p.CallbackURL, ErrInvalidCallback, ErrInsecureCallback); err != nil {
		return nil, err
	}
	for _, f := range []struct {
		name, text string
		is         error
	}{
		{"externalId", p.ExternalID, ErrInvalidExternalID},
		{"purpose", p.Purpose, ErrInvalidPurpose},
		{"receiver.name", p.Receiver.Name, ErrInvalidReceiver},
		{"account", p.Account, ErrEmptyID},
	} {
		if err := reqtext.String(f.text, f.name, "personal", f.is); err != nil {
			return nil, err
		}
	}

	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	var answer paymentAnswer
	if err := c.postPayment(noretry.With(ctx), "/personal/payment/create", false, p, &answer); err != nil {
		switch {
		case !answer.received:
			var out PaymentCreateResponse
			if nofield.Beside(err, &out) && strings.TrimSpace(out.PaymentID) != "" {
				return &out, err
			}

			return nil, err
		case !jsonfield.Whole(jsonfield.WithoutMark(answer.body.Bytes())): // whole JSON is enough
			return nil, outcomeUnknown(err)
		}
	}
	body := jsonfield.WithoutMark(answer.body.Bytes())
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, outcomeUnknown(monobank.ErrEmptyResponse)
	}
	var out PaymentCreateResponse
	err := lenient.Unmarshal(body, &out)
	seen.Decoded(&out, body, err)
	if err != nil {
		err = outcomeUnknown(fmt.Errorf("decode response of POST /personal/payment/create (HTTP 200): %w", err))
		if nofield.Beside(err, &out) && strings.TrimSpace(out.PaymentID) != "" {
			return &out, err
		}

		return nil, err
	}
	if strings.TrimSpace(out.PaymentID) == "" {
		return &out, outcomeUnknown(seen.Missing("paymentId", nofield.Error("the response has no paymentId")))
	}

	return &out, nil
}

// checkReceiver applies the rules listed on [PaymentReceiver].
func checkReceiver(r PaymentReceiver) error {
	var other bool
	var rule string
	switch r.Type {
	case PaymentReceiverIBAN:
		other = r.Card != "" || r.Phone != ""
		digits, ok := strings.CutPrefix(r.IBAN, "UA")
		switch {
		case !ok || len(digits) != 27 || !allDigits(digits):
			rule = "iban must be UA and 27 digits"
		case len(r.Code) > 20 || !allDigits(r.Code):
			rule = "code must have at most 20 digits and nothing else"
		}
	case PaymentReceiverCard:
		other = r.IBAN != "" || r.Name != "" || r.Code != "" || r.Phone != ""
		if n := len(r.Card); n < 13 || n > 19 || !allDigits(r.Card) || !luhn(r.Card) {
			rule = "card must be 13 to 19 digits with a valid check digit"
		}
	case PaymentReceiverPhone:
		other = r.IBAN != "" || r.Name != "" || r.Code != "" || r.Card != ""
		local := len(r.Phone) == 10 && r.Phone[0] == '0'
		full := len(r.Phone) == 12 && strings.HasPrefix(r.Phone, "380")
		if (!local && !full) || !allDigits(r.Phone) {
			rule = "phone must be 0XXXXXXXXX or 380XXXXXXXXX"
		}
	default:
		rule = "type must be iban, card or phone"
	}
	if rule == "" && other {
		rule = "it has details of another type"
	}
	if rule != "" {
		return fmt.Errorf("%w: %s", ErrInvalidReceiver, rule)
	}

	return nil
}

// allDigits reports whether s has nothing but ASCII digits.
func allDigits(s string) bool {
	return strings.Trim(s, "0123456789") == ""
}

// luhn checks the last digit of a string of digits: counted from the right,
// every second digit is doubled, less 9 if that is over 9, and the sum of all
// must end in 0.
func luhn(digits string) bool {
	sum := 0
	for i := range len(digits) {
		d := int(digits[len(digits)-1-i] - '0')
		if i%2 == 1 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
	}

	return sum%10 == 0
}

// outcomeUnknown wraps the reason why the bank's answer to a create
// request, already accepted with 200, gives the caller no payment ID.
func outcomeUnknown(err error) error {
	return notsent.Openf("personal: the payment may have been created, its outcome is unknown: %w", err)
}

// paymentAnswer receives the body of a create response. received is set
// once the bank has answered 200, even if reading the body then fails:
// [monobank.Client.Do] copies only the body of an expected status, and
// [io.Copy] calls ReadFrom before the first read.
type paymentAnswer struct {
	body     bytes.Buffer
	received bool
}

func (a *paymentAnswer) ReadFrom(r io.Reader) (int64, error) {
	a.received = true

	return a.body.ReadFrom(r)
}

// Bytes, Len and Truncate let [monobank.Client.Do] see a refusal in the answer
// and take it back; the error is then its own.
func (a *paymentAnswer) Bytes() []byte { return a.body.Bytes() }

func (a *paymentAnswer) Len() int { return a.body.Len() }

func (a *paymentAnswer) Truncate(n int) {
	a.body.Truncate(n)
	a.received = false
}

func (a *paymentAnswer) Write(p []byte) (int, error) {
	a.received = true

	return a.body.Write(p)
}

// PaymentStatus reads a payment created by this client. The bank returns
// HTTP 400 for an unknown payment ID or one belonging to another client.
// An empty or blank paymentID returns [ErrEmptyID] and nothing is sent.
//
// The call only reads, so the client retries it as it retries a GET.
//
// An answer without a paymentId or a status, {} and null included, is an
// error wrapping [monobank.ErrEmptyResponse]: it says nothing sure about the
// payment. The [PaymentStatus] beside the error holds what could be read. An
// answer about another payment is an error without a result, and so is one with
// a repeated key of a field that is read.
// https://api.monobank.ua/docs/index.html#tag/Platezhi-kliyenta/paths/~1personal~1payment~1status/post
func (c *Client) PaymentStatus(ctx context.Context, paymentID string) (*PaymentStatus, error) {
	if err := checkPaymentID(paymentID); err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	var out PaymentStatus
	if err := c.postPayment(ctx, "/personal/payment/status", true, paymentIDRequest{paymentID}, lenient.Strict(&out)); err != nil {
		return nil, err
	}

	if ofAnotherPayment(&out, paymentID) {
		seen.Drop()

		return nil, errAnotherPayment
	}
	if err := checkStatus(seen, &out); err != nil {
		return &out, err
	}
	seen.Currencies(ccy.Outside, "ccy")

	return &out, nil
}

// CancelPayment cancels a payment still awaiting confirmation. The bank
// returns its updated status. A prompt already sent may remain in the app.
// An empty or blank paymentID returns [ErrEmptyID] and nothing is sent.
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// the bank answers 400 to a cancel of a payment that no longer awaits
// confirmation, so a repeat would report a cancel that worked as a
// failure. After a timeout, a 408 or a 5xx read
// [Client.PaymentStatus].
//
// An error after a 200 says that the payment may be cancelled: the answer
// could not be read, is about another payment, has a repeated key of a field that
// is read, or has no paymentId or no status. Do not repeat the
// cancel, read [Client.PaymentStatus]. For a missing field the error wraps
// [monobank.ErrEmptyResponse], and the [PaymentStatus] beside it holds what
// could be read.
//
// An answer with an errCode, an errorCode or an errorDescription that is not
// blank is an error, and so is one with a field that came twice. If it has the
// paymentId of this payment too, the result comes with the error: the payment
// may be cancelled.
// https://api.monobank.ua/docs/index.html#tag/Platezhi-kliyenta/paths/~1personal~1payment~1cancel/post
func (c *Client) CancelPayment(ctx context.Context, paymentID string) (*PaymentStatus, error) {
	if err := checkPaymentID(paymentID); err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	var answer paymentAnswer
	if err := c.postPayment(noretry.With(ctx), "/personal/payment/cancel", false, paymentIDRequest{paymentID}, &answer); err != nil {
		switch {
		case !answer.received:
			var out PaymentStatus
			if nofield.Beside(err, &out) && strings.TrimSpace(out.PaymentID) != "" && !ofAnotherPayment(&out, paymentID) {
				return &out, err
			}

			return nil, err
		case !jsonfield.Whole(jsonfield.WithoutMark(answer.body.Bytes())): // whole JSON is enough
			return nil, maybeCancelled(err)
		}
	}
	body := jsonfield.WithoutMark(answer.body.Bytes())
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, maybeCancelled(monobank.ErrEmptyResponse)
	}
	var out PaymentStatus
	err := lenient.Unmarshal(body, &out)
	seen.Decoded(&out, body, err)
	if err != nil {
		err = maybeCancelled(fmt.Errorf("decode response of POST /personal/payment/cancel (HTTP 200): %w", err))
		if nofield.Beside(err, &out) && strings.TrimSpace(out.PaymentID) != "" && !ofAnotherPayment(&out, paymentID) {
			return &out, err
		}

		return nil, err
	}
	if ofAnotherPayment(&out, paymentID) {
		seen.Drop()

		return nil, maybeCancelled(errAnotherPayment)
	}
	if err := checkStatus(seen, &out); err != nil {
		return &out, maybeCancelled(err)
	}
	seen.Currencies(ccy.Outside, "ccy")

	return &out, nil
}

// errEmptyPaymentID is ErrEmptyID with the name of the argument.
var errEmptyPaymentID = fmt.Errorf("%w: paymentID", ErrEmptyID)

func checkPaymentID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errEmptyPaymentID
	}

	return reqtext.String(id, "paymentID", "personal", ErrEmptyID)
}

type paymentIDRequest struct {
	PaymentID string `json:"paymentId"`
}

// maybeCancelled wraps the reason why the bank's answer to a cancel, already
// accepted with 200, does not tell the state of the payment.
func maybeCancelled(err error) error {
	return notsent.Openf("personal: the payment may be cancelled, read its status instead of repeating the cancel: %w", err)
}

var errAnotherPayment = jsonfield.Unusable(errors.New("personal: the response is about another payment"))

// ofAnotherPayment reports whether the answer names another payment than id.
func ofAnotherPayment(p *PaymentStatus, id string) bool {
	got := strings.TrimSpace(p.PaymentID)

	return got != "" && got != strings.TrimSpace(id)
}

// checkStatus refuses an answer that does not name the payment or its state.
func checkStatus(seen *undocopt.Answer, p *PaymentStatus) error {
	if strings.TrimSpace(p.PaymentID) == "" {
		return seen.Missing("paymentId", nofield.Error("personal: the response has no paymentId"))
	}
	if strings.TrimSpace(string(p.Status)) == "" {
		return seen.Missing("status", nofield.Error("personal: the response has no status"))
	}

	return nil
}

// postPayment sends in as JSON. read marks a call that changes nothing, so
// that the client retries it as it retries a GET.
func (c *Client) postPayment(ctx context.Context, path string, read bool, in, out any) error {
	data, err := reqtext.Marshal(in, "personal", nil)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(limitkey.With(ctx, path), http.MethodPost, path, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("create payment request: %w", err)
	}
	if read {
		readpost.Mark(req)
	}

	return c.do(req, out, http.StatusOK)
}
