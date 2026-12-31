package acquiring

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
)

// Limits of merchantPaymInfo in the spec (v2412). maxLength counts
// Unicode code points. The spec puts maxItems, a keyword for arrays, on
// the metadata object; the SDK reads it as the number of entries.
const (
	maxOrderTextLength = 280
	maxMetadataEntries = 10
	minDiscountValue   = 0.01
	discountDecimals   = 2
)

// Errors for a request that breaks a rule the acquiring spec (v2412)
// states. Each is returned before any request is sent. The text names the
// field, never its value.
var (
	// ErrSaveCardRequired is returned by [Client.CreateInvoice] when
	// PaymentType is [PaymentVerification] and SaveCardData is nil or its
	// SaveCard is false. The spec makes saveCard: true mandatory for a
	// verification.
	ErrSaveCardRequired = errors.New("acquiring: a verification invoice needs SaveCardData.SaveCard set to true")

	// ErrEmptyRedirectURL is returned by [Client.PaymentDirect] when
	// InitiationKind is [InitClient] and RedirectURL is empty or only
	// whitespace. [Client.WalletPayment] does not return it: its spec asks
	// for no redirectUrl there.
	ErrEmptyRedirectURL = errors.New("acquiring: RedirectURL is required when InitiationKind is client")

	// ErrDestinationTooLong is returned by [Client.CreateInvoice],
	// [Client.PaymentDirect] and [Client.WalletPayment] when
	// MerchantPaymInfo.Destination is longer than 280 characters (Unicode
	// code points, not bytes).
	ErrDestinationTooLong = errors.New("acquiring: MerchantPaymInfo.Destination is longer than 280 characters")

	// ErrCommentTooLong is [ErrDestinationTooLong] for
	// MerchantPaymInfo.Comment.
	ErrCommentTooLong = errors.New("acquiring: MerchantPaymInfo.Comment is longer than 280 characters")

	// ErrTooManyMetadata is returned by the same three calls when
	// MerchantPaymInfo.Metadata has more than 10 entries.
	ErrTooManyMetadata = errors.New("acquiring: MerchantPaymInfo.Metadata has more than 10 entries")

	// ErrInvalidDiscount is returned by the same three calls when an
	// [Adjustment] in MerchantPaymInfo.Discounts or in the Discounts of a
	// MerchantPaymInfo.BasketOrder line has a Value that is less than 0.01
	// or has more than two decimals, or that is not a whole number while
	// Mode is [AdjustmentValue]. A Mode this SDK does not know is checked
	// only for the first two. The error names the adjustment, for example
	// MerchantPaymInfo.BasketOrder[2].Discounts[0].
	ErrInvalidDiscount = errors.New("acquiring: invalid discount")

	// ErrInvalidRequest is returned for a request that breaks another rule
	// of the spec, before it is sent. The text says which:
	//
	//   - any call: text that is not UTF-8, for example in windows-1251, in the
	//     body or the query;
	//   - [Client.WalletPayment]: not exactly one of CardToken, GToken and
	//     AToken, a Currency that is not 1 to 999, or no InitiationKind;
	//   - [Client.SyncPayment]: not exactly one of CardData, ApplePay and
	//     GooglePay, a Currency that is not 1 to 999, an Exp of any of the
	//     three as for [Client.PaymentDirect], an EciIndicator of any of them
	//     that is not empty and not 1 to 3 digits, or a PAN or a CVV that is
	//     not empty in CardData as for [Client.PaymentDirect];
	//   - [Client.PaymentDirect]: a Currency that is neither 0 nor 1 to 999, a
	//     CardData.PAN other than 12 to 19 digits, an Exp other than 4 digits as
	//     MMYY with a month from 01 to 12, or a CVV other than 3 or 4 digits.
	//     Whether the card has expired is for the bank to say;
	//   - [Client.CreateInvoice]: a Currency that is neither 0 nor 1 to 999,
	//     or a negative Validity;
	//   - [Client.SubscriptionCreate]: the same, or an Interval that is not a
	//     number above 0 with one of d, w, m, y;
	//   - [Client.SubscriptionEdit]: an Action other than
	//     [SubscriptionCancel];
	//   - [Client.SubscriptionList], [Client.SubscriptionPayments] and their
	//     All forms: a negative Limit or Page;
	//   - [Client.MonoPayKeyImport]: a blank KeyValue;
	//   - [Client.Receipt]: an email of whitespace only;
	//   - [Client.POSTransactionCancelWithResponse] and
	//     [Client.POSTransactionCancel]: a Language other than
	//     [POSLanguageUkrainian] and [POSLanguageEnglish].
	ErrInvalidRequest = errors.New("acquiring: invalid request")
)

// checkVerification returns [ErrSaveCardRequired] for a verification
// invoice that does not save the card.
func checkVerification(t PaymentType, save *SaveCardData) error {
	if t == PaymentVerification && (save == nil || !save.SaveCard) {
		return ErrSaveCardRequired
	}

	return nil
}

// checkRedirectURL returns [ErrEmptyRedirectURL] for a payment by the
// client without a return address.
func checkRedirectURL(kind InitiationKind, redirectURL string) error {
	if kind == InitClient && strings.TrimSpace(redirectURL) == "" {
		return ErrEmptyRedirectURL
	}

	return nil
}

// checkOrderData checks info against the limits of the spec, in the order
// that the godoc of the calls states: Destination, Comment, Metadata,
// Discounts, then the Discounts of each basket line.
func checkOrderData(info *MerchantPaymInfo) error {
	if info == nil {
		return nil
	}
	if utf8.RuneCountInString(info.Destination) > maxOrderTextLength {
		return ErrDestinationTooLong
	}
	if utf8.RuneCountInString(info.Comment) > maxOrderTextLength {
		return ErrCommentTooLong
	}
	if len(info.Metadata) > maxMetadataEntries {
		return ErrTooManyMetadata
	}
	if err := checkDiscounts("MerchantPaymInfo", info.Discounts); err != nil {
		return err
	}
	for i := range info.BasketOrder {
		owner := "MerchantPaymInfo.BasketOrder[" + strconv.Itoa(i) + "]"
		if err := checkDiscounts(owner, info.BasketOrder[i].Discounts); err != nil {
			return err
		}
	}

	return nil
}

// checkDiscounts returns [ErrInvalidDiscount] for the first adjustment
// whose Value the spec does not allow. owner is the field that holds them.
//
// The spec says that the bank drops the extra decimals of a percent. They
// are refused all the same (multipleOf 0.01), so that a discount does not
// change without the caller knowing.
func checkDiscounts(owner string, discounts []Adjustment) error {
	for i, d := range discounts {
		decimals := decimalsOf(d.Value)
		// Negated, so that NaN is refused too.
		if !(d.Value >= minDiscountValue) || math.IsInf(d.Value, 1) || decimals > discountDecimals {
			return fmt.Errorf("%w: %s.Discounts[%d].Value must be at least 0.01 with at most two decimals",
				ErrInvalidDiscount, owner, i)
		}
		if d.Mode == AdjustmentValue && decimals > 0 {
			return fmt.Errorf("%w: %s.Discounts[%d].Value must be a whole number of kopiykas when Mode is VALUE",
				ErrInvalidDiscount, owner, i)
		}
	}

	return nil
}

// decimalsOf counts the digits after the point in the shortest decimal
// that reads back as v, which is the number encoding/json sends. So 0.29
// has two, although 0.29*100 is not a whole number in binary.
func decimalsOf(v float64) int {
	_, fraction, _ := strings.Cut(strconv.FormatFloat(v, 'f', -1, 64), ".")

	return len(fraction)
}

// invalid is [ErrInvalidRequest] with the rule, which names the field and
// never its value.
func invalid(rule string) error { return fmt.Errorf("%w: %s", ErrInvalidRequest, rule) }

// oneOf reports whether exactly one of set is true.
func oneOf(set ...bool) bool {
	n := 0
	for _, s := range set {
		if s {
			n++
		}
	}

	return n == 1
}

// checkWalletPayment checks what the schema of wallet/payment requires. An
// InitiationKind this SDK does not know is left to the bank.
func checkWalletPayment(in *WalletPaymentRequest) error {
	switch {
	case !oneOf(in.CardToken != "", in.GToken != "", in.AToken != ""):
		return invalid("WalletPaymentRequest needs exactly one of CardToken, GToken and AToken")
	case in.Currency == 0:
		return invalid("WalletPaymentRequest.Currency is required")
	case !ccy.Valid(in.Currency):
		return invalidCurrency("WalletPaymentRequest")
	case strings.TrimSpace(string(in.InitiationKind)) == "":
		return invalid("WalletPaymentRequest.InitiationKind is required")
	}

	return nil
}

// checkSyncPayment does the same for invoice/sync-payment, whose schema
// has no initiationKind.
func checkSyncPayment(in *SyncPaymentRequest) error {
	switch {
	case !oneOf(in.CardData != nil, in.ApplePay != nil, in.GooglePay != nil):
		return invalid("SyncPaymentRequest needs exactly one of CardData, ApplePay and GooglePay")
	case in.Currency == 0:
		return invalid("SyncPaymentRequest.Currency is required")
	case !ccy.Valid(in.Currency):
		return invalidCurrency("SyncPaymentRequest")
	case in.ApplePay != nil:
		return cmp.Or(checkExpiry("SyncPaymentRequest.ApplePay.Exp", in.ApplePay.Exp),
			checkECI("SyncPaymentRequest.ApplePay.EciIndicator", in.ApplePay.EciIndicator))
	case in.GooglePay != nil:
		return cmp.Or(checkExpiry("SyncPaymentRequest.GooglePay.Exp", in.GooglePay.Exp),
			checkECI("SyncPaymentRequest.GooglePay.EciIndicator", in.GooglePay.EciIndicator))
	}
	card := in.CardData
	err := cmp.Or(checkCard("SyncPaymentRequest.CardData", card.PAN, card.Exp),
		checkECI("SyncPaymentRequest.CardData.EciIndicator", card.EciIndicator))
	if err != nil || card.CVV == "" {
		return err // the spec does not require the CVV here
	}

	return checkCVV("SyncPaymentRequest.CardData.CVV", card.CVV)
}

// checkECI notices another value, such as the expiry, in the place of the
// indicator. The spec only shows "02". It requires the field too, but whether
// it may be empty is left to the bank.
func checkECI(field, eci string) error {
	if eci != "" && !isDigits(eci, 1, 3) {
		return invalid(field + " must be 1 to 3 digits")
	}

	return nil
}

// checkCardData checks the form of the card of payment-direct.
func checkCardData(card CardData) error {
	if err := checkCard("PaymentDirectRequest.CardData", card.PAN, card.Exp); err != nil {
		return err
	}

	return checkCVV("PaymentDirectRequest.CardData.CVV", card.CVV)
}

// checkCard checks the number and the expiry of the card in owner. The spec
// gives the number no length: 12 to 19 digits are those of ISO/IEC 7812 that
// cards have. The check digit is not looked at, since the spec asks for it only
// in test mode.
func checkCard(owner, pan, exp string) error {
	if !isDigits(pan, 12, 19) {
		return invalid(owner + ".PAN must be 12 to 19 digits and nothing else")
	}

	return checkExpiry(owner+".Exp", exp)
}

// checkExpiry checks for "mmyy", the only form in the spec. A date in the past
// is left to the bank, as the test mode takes one.
func checkExpiry(field, exp string) error {
	if !isDigits(exp, 4, 4) || exp[:2] < "01" || exp[:2] > "12" {
		return invalid(field + " must be MMYY, four digits with a month from 01 to 12")
	}

	return nil
}

// checkCVV takes 3 digits, as the docs describe the code, and 4, since they
// also say that the test mode takes any.
func checkCVV(field, cvv string) error {
	if !isDigits(cvv, 3, 4) {
		return invalid(field + " must be 3 or 4 digits")
	}

	return nil
}

// isDigits reports whether s is from least to most ASCII digits.
func isDigits(s string, least, most int) bool {
	return len(s) >= least && len(s) <= most && strings.Trim(s, "0123456789") == ""
}

// checkInterval accepts the form the spec gives, {number}{unit}, with the
// units of its examples. A number of 0 names no interval.
func checkInterval(interval string) error {
	number := strings.TrimRight(interval, "dwmy")
	digits := strings.Trim(number, "0123456789") == ""
	if len(interval)-len(number) != 1 || !digits || strings.Trim(number, "0") == "" {
		return invalid("SubscriptionCreateRequest.Interval must be a number above 0 and one of d, w, m, y, such as 1m")
	}

	return nil
}

func invalidCurrency(request string) error {
	return invalid(request + ".Currency must be a code from 1 to 999")
}

// checkRequestCurrency refuses a number that is no currency code in request, the name
// of the type. Zero stays off the wire.
func checkRequestCurrency(request string, code currency.Code) error {
	if code != 0 && !ccy.Valid(code) {
		return invalidCurrency(request)
	}

	return nil
}

// checkCurrencyAndValidity does the same, and refuses a negative lifetime,
// whose zero stays off the wire too.
func checkCurrencyAndValidity(request string, code currency.Code, validity int64) error {
	if err := checkRequestCurrency(request, code); err != nil {
		return err
	}
	if validity < 0 {
		return invalid(request + ".Validity must not be negative")
	}

	return nil
}

// checkPage checks the period and the page of a subscription list. The
// query has whole seconds, so they are what is compared.
func checkPage(from, to time.Time, limit, page int) error {
	switch {
	case !to.IsZero() && to.Unix() < from.Unix():
		return fmt.Errorf("%w: DateFrom is after DateTo", ErrInvalidPeriod)
	case limit < 0:
		return invalid("Limit must not be negative")
	case page < 0:
		return invalid("Page must not be negative")
	}

	return nil
}

// marshalOrder returns the JSON of in, a request with order data info. A
// basket line that costs nothing gets "total":0, which omitempty of
// [BasketItem.Total] drops. Any other request is what encoding/json makes
// of in.
func marshalOrder(in any, info *MerchantPaymInfo) ([]byte, error) {
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil || info == nil || !slices.ContainsFunc(info.BasketOrder, isFreeLine) {
		return body, err
	}
	var req, order object
	var lines []object
	if err := errors.Join(
		json.Unmarshal(body, &req),
		json.Unmarshal(req["merchantPaymInfo"], &order),
		json.Unmarshal(order["basketOrder"], &lines),
	); err != nil {
		return nil, err
	}
	for i, line := range info.BasketOrder {
		if isFreeLine(line) {
			lines[i]["total"] = json.RawMessage("0")
		}
	}
	if order["basketOrder"], err = reqtext.Marshal(lines, "acquiring", ErrInvalidRequest); err != nil {
		return nil, err
	}
	if req["merchantPaymInfo"], err = reqtext.Marshal(order, "acquiring", ErrInvalidRequest); err != nil {
		return nil, err
	}

	return reqtext.Marshal(req, "acquiring", ErrInvalidRequest)
}

func isFreeLine(line BasketItem) bool {
	_, _, total, ok := lineTotal(line.Qty, line.Sum)

	return ok && total == 0 && line.Total == 0
}
