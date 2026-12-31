package business

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// WebhookEventType is what happened to a payment, from the company's side.
// The bank sends it in the signed X-Bank-Event-Type header, not in the body.
// https://corp-api.monobank.ua/client-specification.yaml
type WebhookEventType string

// The event types the specification lists.
// https://corp-api.monobank.ua/client-specification.yaml
const (
	// WebhookPaymentIncoming is money received on the company's account.
	WebhookPaymentIncoming WebhookEventType = "payment.incoming"
	// WebhookPaymentOutgoing is money sent from the company's account.
	WebhookPaymentOutgoing WebhookEventType = "payment.outgoing"
)

// known reports whether the specification lists t.
func (t WebhookEventType) known() bool {
	return t == WebhookPaymentIncoming || t == WebhookPaymentOutgoing
}

// WebhookEvent is a payment event of the corp-api webhook.
//
// Count money as received only when Type is [WebhookPaymentIncoming],
// Payment.Status is [OperationDone] and Payment.Reverse is false. Handle a
// reversal separately. Events may arrive out of order and more than once, so
// keep the state of a payment by Payment.ID.
//
// The "version" of the body is not checked: the spec gives only 1 and does not
// say what another would change, so an event with another version, or none, is
// read by the same rules.
//
// [WebhookEvent.LogValue] and [WebhookEvent.Format] mask personal data.
// https://corp-api.monobank.ua/docs/#tag/webhooks
type WebhookEvent struct {
	// EventID and DeliveryID are X-Bank-Event-Id and X-Bank-Delivery-Id.
	// They are for auditing: a repeated delivery may have new ones, so tell
	// repeats by [WebhookEvent.DedupKey]. Per bank support (2026-12-24),
	// DeliveryID is unique per attempt. A transfer between accounts of the
	// same company produces two events. The answer about reversals in
	// events was ambiguous, so handle a reversed payment separately. In the
	// statement a reversal is an operation of its own, see [StatementItem].
	EventID, DeliveryID string
	// Type is X-Bank-Event-Type. It tells the direction of the payment.
	Type WebhookEventType
	// Timestamp is X-Bank-Timestamp: when the bank signed this delivery.
	Timestamp time.Time
	Payment   WebhookPayment
}

// DedupKey is the same for every delivery of one event:
// "id|status|reverse|type", for example
// "payment_123|DONE|false|payment.incoming". In each part "%" is written as
// "%25" and "|" as "%7C". The payment id alone is not enough: a payment
// that goes from PENDING to DONE, and its reversal, are events of their own.
func (e WebhookEvent) DedupKey() string {
	return strings.Join([]string{
		escapeKeyPart(e.Payment.ID),
		escapeKeyPart(string(e.Payment.Status)),
		strconv.FormatBool(e.Payment.Reverse),
		escapeKeyPart(string(e.Type)),
	}, "|")
}

// escapeKeyPart keeps the parts of a dedup key apart. "%" goes first: done
// second, it would also escape the "%7C" just written, and done never, a "|"
// and a "%7C" of the bank's would look the same. monobank-rs writes the same
// keys, so the two SDKs can share a store.
func escapeKeyPart(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "%", "%25"), "|", "%7C")
}

// LogValue implements [slog.LogValuer]: the headers' values and the masked
// view of [WebhookPayment.LogValue].
func (e WebhookEvent) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("eventId", e.EventID),
		slog.String("deliveryId", e.DeliveryID),
		slog.String("type", string(e.Type)),
		slog.Time("timestamp", e.Timestamp),
		slog.Attr{Key: "payment", Value: e.Payment.LogValue()},
	)
}

// Format prints, for every verb, the masked view that
// [WebhookEvent.LogValue] gives slog.
func (e WebhookEvent) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// WebhookPayment is the payment of a [WebhookEvent] at the stage the event
// reports. A field the bank left out or sent as null is empty.
//
// It differs from [StatementItem] in how the amount is written, see Amount.
// https://corp-api.monobank.ua/client-specification.yaml
type WebhookPayment struct {
	// ID is the same in every event of the payment.
	ID string `json:"id"`
	// ExternalReference is the reference the company gave the payment.
	ExternalReference string        `json:"externalReference,omitempty"`
	Time              epoch.Seconds `json:"time"`
	CompletedTime     epoch.Seconds `json:"completedTime,omitzero"`
	Description       string        `json:"description,omitempty"`
	// Amount is the number as the bank wrote it, in major units: 1500.00 is
	// 1500 hryvnias. In the statement ([StatementItem.Amount]) amount is an
	// integer in kopiykas with a sign; here it is a decimal in hryvnias, and
	// the direction is told by [WebhookEvent.Type], not by the sign. Use
	// [WebhookPayment.AmountMoney] to calculate with it.
	Amount json.Number `json:"amount"`
	// CurrencyCode is an ISO 4217 letter code such as "UAH", as sent. An
	// event with a number that is not 1 to 999 there is an unparsed one.
	CurrencyCode     string `json:"currencyCode"`
	ReceiptID        string `json:"receiptId,omitempty"`
	SalaryRegistryID string `json:"salaryRegistryId,omitempty"`
	CounterEdrpou    string `json:"counterEdrpou,omitempty"`
	CounterIBAN      string `json:"counterIban,omitempty"`
	CompanyIBAN      string `json:"companyIban,omitempty"`
	CounterName      string `json:"counterName,omitempty"`
	// Reverse is true when the event reports the payment being reversed.
	Reverse bool `json:"reverse"`
	// Status may hold a value newer than the Operation* constants.
	Status OperationStatus `json:"status"`
	// UltimateDebit is the actual payer, when the bank names one.
	UltimateDebit *StatementUltimateDebit `json:"ultimateDebit,omitempty"`
}

// AmountMoney returns Amount in minor units, calculated from the text
// without a floating-point number. The error is
//   - [ErrUnknownCurrency] when CurrencyCode is not a currency with a known
//     number of decimals;
//   - [money.ErrOverflow] when the amount does not fit in [money.Money];
//   - another error when Amount is not a number, or has a non-zero digit
//     past the currency's decimals (0.001 UAH). Zeros there are dropped, so
//     1500.00 JPY is 1500.
//
// The error text never contains the amount or the currency code as sent. A
// repeated delivery fails the same way, so store the event instead of
// asking the bank to repeat it.
func (p WebhookPayment) AmountMoney() (money.Money, error) {
	code, ok := currency.Parse(p.CurrencyCode)
	if !ok || !hasCheckedDecimals(code) {
		return money.Money{}, fmt.Errorf("%w: the webhook payment's currencyCode", ErrUnknownCurrency)
	}
	if !isJSONNumber(string(p.Amount)) {
		return money.Money{}, errors.New("business: the webhook payment's amount is not a number")
	}
	minor, err := decimalToMinor(string(p.Amount), code.Decimals())
	if err != nil {
		return money.Money{}, fmt.Errorf("%w (%s)", err, code)
	}

	return money.New(minor, code), nil
}

var errAmountDecimals = errors.New("business: the webhook payment's amount has more decimals than its currency")

// decimalToMinor converts a JSON number to minor units. The number is its
// digits times a power of ten; the zeros at the end of the digits move into
// the power, and what is left must be an integer. The number is written out
// only once its length is known to fit.
func decimalToMinor(number string, decimals int) (int64, error) {
	unsigned, negative := strings.CutPrefix(number, "-")
	mantissa, exponent := unsigned, 0
	if at := strings.IndexAny(unsigned, "eE"); at >= 0 {
		mantissa, exponent = unsigned[:at], clampedExponent(unsigned[at+1:])
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return 0, nil
	}
	significant := strings.TrimRight(digits, "0")
	power := exponent - len(fraction) + decimals + len(digits) - len(significant)
	switch {
	case power < 0:
		return 0, errAmountDecimals
	case len(significant)+power > maxInt64Digits:
		return 0, fmt.Errorf("%w: the webhook payment's amount", money.ErrOverflow)
	}
	text := significant + strings.Repeat("0", power)
	if negative {
		text = "-" + text
	}
	minor, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		// Only digits, so the number is too large. err quotes it.
		return 0, fmt.Errorf("%w: the webhook payment's amount", money.ErrOverflow)
	}

	return minor, nil
}

// maxInt64Digits is how many digits math.MaxInt64 has.
const maxInt64Digits = 19

// exponentLimit is past any exponent a number that fits in memory can make
// up for with its digits, and far from the limits of int.
const exponentLimit = 1 << 30

// clampedExponent reads the exponent of a JSON number, limited to
// ±exponentLimit.
func clampedExponent(s string) int {
	n, err := strconv.ParseInt(s, 10, 32)
	switch {
	case err != nil && strings.HasPrefix(s, "-"), n < -exponentLimit:
		return -exponentLimit
	case err != nil, n > exponentLimit:
		return exponentLimit
	}

	return int(n)
}

// isJSONNumber reports whether s is a number as JSON writes it, with nothing
// around it.
func isJSONNumber(s string) bool {
	v, _ := eventjson.Read([]byte(s))
	n, ok := v.(json.Number)

	return ok && string(n) == s
}

// LogValue implements [slog.LogValuer], hiding the names, the
// codes and both IBANs as a whole: an event is logged on arrival, and its
// id finds the same operation in the statement. externalReference is
// shown, as for a [StatementItem]: it is the merchant's own reference,
// not personal data.
func (p WebhookPayment) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", p.ID),
		slog.String("externalReference", p.ExternalReference),
		slog.Time("time", p.Time.Time),
		slog.String("amount", string(p.Amount)),
		slog.String("currencyCode", p.CurrencyCode),
		slog.String("status", string(p.Status)),
		slog.Bool("reverse", p.Reverse),
		slog.Bool("descriptionSet", p.Description != ""),
		slog.Bool("receiptIdSet", p.ReceiptID != ""),
		slog.Bool("salaryRegistryIdSet", p.SalaryRegistryID != ""),
		slog.String("companyIban", redact.Secret(p.CompanyIBAN)),
		slog.String("counterIban", redact.Secret(p.CounterIBAN)),
		slog.String("counterEdrpou", redact.ID(p.CounterEdrpou)),
		slog.String("counterName", redact.Secret(p.CounterName)),
		slog.Bool("ultimateDebitSet", p.UltimateDebit != nil),
	)
}

// Format prints, for every verb, the masked view that
// [WebhookPayment.LogValue] gives slog.
func (p WebhookPayment) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// parseWebhookEvent reads a delivery whose signature matched. It returns
// either the event or, for one this SDK cannot read, an [UnparsedWebhook]:
// the bank never repeats a delivery it was told is malformed, so the event
// has to reach the application in some form. UnparsedWebhook.Body is body
// itself, so the caller must not reuse it; WebhookEvent holds copies.
func parseWebhookEvent(h webhookHeaders, body []byte) (*WebhookEvent, *UnparsedWebhook) {
	eventType := WebhookEventType(h.eventType)
	p, reason := WebhookPayment{}, unknownTypeReason(eventType)
	if reason == "" {
		p, reason = readWebhookPayment(body)
	}
	if reason != "" {
		return nil, &UnparsedWebhook{
			EventID: h.eventID, DeliveryID: h.deliveryID, Type: eventType, Timestamp: h.sentAt,
			Body: body, Reason: reason,
		}
	}

	return &WebhookEvent{
		EventID: h.eventID, DeliveryID: h.deliveryID, Type: eventType, Timestamp: h.sentAt, Payment: p,
	}, nil
}
