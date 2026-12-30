package acquiring

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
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
	//   - [Client.WalletPayment]: not exactly one of CardToken, GToken and
	//     AToken, no Currency or no InitiationKind;
	//   - [Client.SyncPayment]: not exactly one of CardData, ApplePay and
	//     GooglePay, or no Currency;
	//   - [Client.SubscriptionCreate]: an Interval that is not a number
	//     above 0 with one of d, w, m, y;
	//   - [Client.SubscriptionEdit]: an Action other than
	//     [SubscriptionCancel];
	//   - [Client.SubscriptionList], [Client.SubscriptionPayments] and their
	//     All forms: a negative Limit or Page;
	//   - [Client.MonoPayKeyImport]: a blank KeyValue;
	//   - [Client.Receipt]: an email of whitespace only;
	//   - [Client.POSTransactionCancelWithResponse] and
	//     [Client.POSTransactionCancel]: a Language other than
	//     [POSLanguageUkrainian] and [POSLanguageEnglish];
	//   - the calls that send the headers of [WithCMS], if it was given a
	//     version without a name or a value of whitespace only.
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
