package installment

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/webhookurl"
)

// maxPhoneDigits is the most digits an international number has after the
// "+" (ITU-T E.164). The spec asks for the international format without a
// length, so the limit is the SDK's own rule.
const maxPhoneDigits = 15

// validatePhone enforces the shape of an international number: a leading
// "+" followed by 1 to 15 digits. The shortest length varies by country,
// so it is left to the bank.
func validatePhone(phone string) error {
	if phone == "" {
		return ErrEmptyPhone
	}
	if len(phone) < 2 || len(phone) > 1+maxPhoneDigits || phone[0] != '+' {
		return ErrInvalidPhone
	}
	for _, r := range phone[1:] {
		if r < '0' || r > '9' {
			return ErrInvalidPhone
		}
	}
	return nil
}

// Minimums of the published spec. The schema of CreateOrderRequest gives
// 2 UAH for total_sum, while the text on order errors gives 1 UAH. Only
// what both refuse is refused here, and the bank decides on the rest.
const (
	minOrderKopecks   = 100
	minReturnKopecks  = 100
	minProductCount   = 1
	minProductKopecks = 1
	maxNameCharacters = 500
)

// Other limits of CreateOrderRequest and the schemas it refers to.
const (
	maxStoreOrderIDCharacters = 64
	maxPointIDCharacters      = 50
	minParts                  = 3
	maxParts                  = 25
)

// nilUUID has the form of a UUID but names no order.
const nilUUID = "00000000-0000-0000-0000-000000000000"

func checkMinimumSum(field string, sum Money, minKopecks int64) error {
	if sum.Kopecks < minKopecks {
		return fmt.Errorf("%w: %s must be at least %s UAH", ErrBelowMinimum, field, MoneyFromKopecks(minKopecks))
	}

	return nil
}

func isBlank(s string) bool { return strings.TrimSpace(s) == "" }

// checkProducts holds the limits of the Product schema and of the list
// itself, which the spec states alike for an order and for a QR cart.
func checkProducts(products []Product) error {
	if len(products) == 0 {
		return ErrEmptyProducts
	}
	for i := range products {
		if name := products[i].Name; isBlank(name) || utf8.RuneCountInString(name) > maxNameCharacters {
			return fmt.Errorf("%w: products[%d].name must have 1 to %d characters, not only whitespace",
				ErrInvalidProductName, i, maxNameCharacters)
		}
		if products[i].Count < minProductCount {
			return fmt.Errorf("%w: products[%d].count must be at least %d", ErrBelowMinimum, i, minProductCount)
		}
		if int64(products[i].Count) > math.MaxInt32 {
			return fmt.Errorf("%w: products[%d].count must be at most %d", ErrInvalidProductCount, i, math.MaxInt32)
		}
		if err := checkMinimumSum(fmt.Sprintf("products[%d].sum", i), products[i].Sum, minProductKopecks); err != nil {
			return err
		}
	}

	return nil
}

// isUUID reports whether s is 8-4-4-4-12 hexadecimal digits, in either
// case, and not the nil UUID. Other spellings of a UUID (braces, a
// urn:uuid: prefix, no hyphens) are not what format uuid means.
func isUUID(s string) bool {
	if len(s) != len(nilUUID) || s == nilUUID {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return false
			}
		}
	}

	return true
}

var errInsecureResultCallback = fmt.Errorf(
	"%w: it must be https for non-loopback hosts (WithInsecureResultCallback allows http)", ErrInvalidResultCallback)

// checkResultCallback refuses an address that cannot get a callback, and one
// with http on a host that is not loopback unless allowHTTP is set. That check
// is the last one of webhookurl.Check, so allowHTTP hides no other fault.
func checkResultCallback(address string, allowHTTP bool) error {
	err := webhookurl.Check(address, ErrInvalidResultCallback, errInsecureResultCallback)
	if allowHTTP && errors.Is(err, errInsecureResultCallback) {
		return nil
	}

	return err
}

func (c *Client) checkQRCart(in *CreateQRCartRequest) error {
	switch {
	case in == nil:
		return ErrNilRequest
	case isBlank(in.QRID):
		return ErrEmptyQRID
	case !isUUID(in.StoreOrderID):
		return fmt.Errorf("%w: store_order_id of a QR cart must be a UUID of 8-4-4-4-12 hexadecimal digits, not all zeros",
			ErrInvalidStoreOrderID)
	case isBlank(in.ResultCallback):
		return ErrEmptyResultCallback
	}
	if err := checkResultCallback(in.ResultCallback, c.allowInsecureResultCallback); err != nil {
		return err
	}

	return checkProducts(in.Products)
}

// checkOrder holds the limits that the spec states for an order, and the
// SDK's own rules for values that cannot be right, in the order of its
// fields. The godoc of [Client.CreateOrder] promises that
// order.
func (c *Client) checkOrder(in *CreateOrderRequest) error {
	if in == nil {
		return ErrNilRequest
	}
	if isBlank(in.StoreOrderID) || utf8.RuneCountInString(in.StoreOrderID) > maxStoreOrderIDCharacters {
		return fmt.Errorf("%w: store_order_id of an order must have 1 to %d characters, not only whitespace",
			ErrInvalidStoreOrderID, maxStoreOrderIDCharacters)
	}
	if err := validatePhone(in.ClientPhone); err != nil {
		return fmt.Errorf("%w: client_phone", err)
	}
	if err := checkMinimumSum("total_sum", in.TotalSum, minOrderKopecks); err != nil {
		return err
	}
	if err := checkInvoice(&in.Invoice); err != nil {
		return err
	}
	if err := checkPrograms(in.AvailablePrograms); err != nil {
		return err
	}
	if err := checkProducts(in.Products); err != nil {
		return err
	}
	if err := checkResultCallback(in.ResultCallback, c.allowInsecureResultCallback); err != nil { // an empty one is not sent
		return err
	}
	if err := checkAdditionalParams(in.AdditionalParams); err != nil {
		return err
	}
	if info := in.FinancialCompanyMerchantInfo; info != nil && !onlyDigits(info.EDRPOUCode) {
		return fmt.Errorf("%w: financial_company_merchant_info.edrpou_code must have only digits", ErrInvalidEDRPOUCode)
	}

	return nil
}

// checkReturn holds the limits of a return in the order that the godoc of
// [Client.ReturnOrder] promises, the one of monobank-rs.
func checkReturn(in *ReturnRequest) error {
	switch {
	case in == nil:
		return ErrNilRequest
	case isBlank(in.OrderID):
		return ErrEmptyOrderID
	case isBlank(in.StoreReturnID):
		return ErrEmptyStoreReturnID
	}
	if err := checkMinimumSum("sum", in.Sum, minReturnKopecks); err != nil {
		return err
	}
	if in.AdditionalParams != nil && in.AdditionalParams.NDS != nil {
		return checkMinimumSum("additional_params.nds", *in.AdditionalParams.NDS, 0)
	}

	return nil
}

// checkReportDate drops the error of time.Parse, which quotes the value.
func checkReportDate(date string) error {
	if isBlank(date) {
		return ErrEmptyDate
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return ErrInvalidDate
	}

	return nil
}

// checkLetter holds the limits of the three guarantee letter calls in the
// order that the godoc of [Client.GuaranteeLetterPDF] promises, the one of
// monobank-rs.
func checkLetter(in *OrderDataRequest) error {
	switch {
	case in == nil:
		return ErrNilRequest
	case isBlank(in.OrderID):
		return ErrEmptyOrderID
	// An empty number is left out of the request.
	case in.Invoice != nil && in.Invoice.Number != "" && isBlank(in.Invoice.Number):
		return fmt.Errorf("%w: invoice.number is only whitespace", ErrInvalidInvoice)
	}
	if in.Invoice != nil && in.Invoice.Date != "" {
		return checkInvoiceDate(in.Invoice.Date)
	}

	return nil
}

func checkInvoiceDate(date string) error {
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		// A parse error would quote the invoice date.
		return fmt.Errorf("%w: invoice.date must be a date in the form YYYY-MM-DD", ErrInvalidInvoice)
	}
	return nil
}

func checkInvoice(in *CreateOrderInvoice) error {
	if isBlank(in.Number) {
		return fmt.Errorf("%w: invoice.number is empty or only whitespace", ErrInvalidInvoice)
	}
	if err := checkInvoiceDate(in.Date); err != nil {
		return err
	}
	if in.Source != SourceInternet && in.Source != SourceStore {
		return fmt.Errorf("%w: invoice.source must be %s or %s", ErrInvalidInvoice, SourceInternet, SourceStore)
	}
	// An empty one is left out of the request.
	if in.PointID != "" && (isBlank(in.PointID) || utf8.RuneCountInString(in.PointID) > maxPointIDCharacters) {
		return fmt.Errorf("%w: invoice.point_id must have at most %d characters, not only whitespace",
			ErrInvalidInvoice, maxPointIDCharacters)
	}

	return nil
}

// checkAdditionalParams holds the SDK's own rules only: the spec gives these
// fields no limit. An empty phone and a nil amount are left out of the
// request.
func checkAdditionalParams(in *CreateAdditionalParams) error {
	if in == nil {
		return nil
	}
	if in.SellerPhone != "" {
		if err := validatePhone(in.SellerPhone); err != nil {
			return fmt.Errorf("%w: additional_params.seller_phone", err)
		}
	}
	if in.NDS != nil {
		if err := checkMinimumSum("additional_params.nds", *in.NDS, 0); err != nil {
			return err
		}
	}
	if in.ExtInitialSum != nil {
		return checkMinimumSum("additional_params.ext_initial_sum", *in.ExtInitialSum, 0)
	}

	return nil
}

func checkPrograms(programs []Program) error {
	if len(programs) != 1 {
		return fmt.Errorf("%w: available_programs must have exactly one item", ErrInvalidPrograms)
	}
	const field = "available_programs[0].available_parts_count"
	counts := programs[0].AvailablePartsCount
	if len(counts) == 0 {
		return fmt.Errorf("%w: %s must have at least one item", ErrInvalidPrograms, field)
	}
	for i, parts := range counts {
		if parts < minParts || parts > maxParts {
			return fmt.Errorf("%w: %s[%d] must be from %d to %d", ErrInvalidPrograms, field, i, minParts, maxParts)
		}
	}

	return nil
}

// onlyDigits reports whether s has only ASCII digits, which an empty
// text does: the field is then left out of the request.
func onlyDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

// ValidateClientLegacy is the deprecated client validation. It
// returns the full information (full name, INN) when the client is
// found. A response without found is [ErrIncompleteResponse], not a
// client who was not found. A Client that is not an object is nil, and a field
// of it that is not text is empty.
//
// POST /api/client/validate  (200 → ValidateClientResponse)
//
// Deprecated: use [Client.ValidateClient] (v2) for every new
// integration.
func (c *Client) ValidateClientLegacy(ctx context.Context, phone string) (*ValidateClientResponse, error) {
	if err := validatePhone(phone); err != nil {
		return nil, err
	}
	// A pointer tells a found that was not sent from false.
	var out struct {
		Found  *bool             `json:"found"`
		Client soft[*clientWire] `json:"client"`
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(ctx, "/api/client/validate",
		ValidateClientRequest{Phone: phone}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if out.Found == nil {
		return nil, incomplete(seen, "found", "no found")
	}

	return &ValidateClientResponse{Found: *out.Found, Client: out.Client.v.info()}, nil
}

// ValidateClient checks whether the phone belongs to a monobank
// client. It returns only the found flag, with no personal data
// (unlike the deprecated version). The phone is + and 1 to 15 digits;
// another one is [ErrInvalidPhone], nothing sent. A response without the flag is
// [ErrIncompleteResponse], so false with a nil error means that the
// bank said so.
//
// POST /api/v2/client/validate  (200 → ValidateClientSimpleResponse)
func (c *Client) ValidateClient(ctx context.Context, phone string) (bool, error) {
	if err := validatePhone(phone); err != nil {
		return false, err
	}
	var out struct {
		Found *bool `json:"found"`
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(ctx, "/api/v2/client/validate",
		ValidateClientRequest{Phone: phone}, &out, http.StatusOK); err != nil {
		return false, err
	}
	if out.Found == nil {
		return false, incomplete(seen, "found", "no found")
	}

	return *out.Found, nil
}
