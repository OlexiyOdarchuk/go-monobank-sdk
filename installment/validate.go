package installment

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

// validatePhone enforces the minimum shape Mono accepts: a leading
// "+" followed by digits only. Lengths vary by country, so length
// is not bounded here — the bank rejects too-short numbers anyway.
func validatePhone(phone string) error {
	if phone == "" {
		return ErrEmptyPhone
	}
	if len(phone) < 2 || phone[0] != '+' {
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

func checkQRCart(in *CreateQRCartRequest) error {
	switch {
	case in == nil:
		return ErrNilRequest
	case isBlank(in.QRID):
		return ErrEmptyQRID
	case !isUUID(in.StoreOrderID):
		return ErrInvalidStoreOrderID
	case isBlank(in.ResultCallback):
		return ErrEmptyResultCallback
	}

	return checkProducts(in.Products)
}

// ValidateClientLegacy is the deprecated client validation. It
// returns the full information (full name, INN) when the client is
// found. A response without found is [ErrIncompleteResponse], not a
// client who was not found.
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
		Found  *bool       `json:"found"`
		Client *ClientInfo `json:"client"`
	}
	if err := c.doJSON(ctx, "/api/client/validate",
		ValidateClientRequest{Phone: phone}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if out.Found == nil {
		return nil, fmt.Errorf("%w: no found", ErrIncompleteResponse)
	}

	return &ValidateClientResponse{Found: *out.Found, Client: out.Client}, nil
}

// ValidateClient checks whether the phone belongs to a monobank
// client. It returns only the found flag, with no personal data
// (unlike the deprecated version). A response without the flag is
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
	if err := c.doJSON(ctx, "/api/v2/client/validate",
		ValidateClientRequest{Phone: phone}, &out, http.StatusOK); err != nil {
		return false, err
	}
	if out.Found == nil {
		return false, fmt.Errorf("%w: no found", ErrIncompleteResponse)
	}

	return *out.Found, nil
}
