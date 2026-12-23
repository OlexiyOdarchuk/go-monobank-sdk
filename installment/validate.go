package installment

import (
	"context"
	"fmt"
	"net/http"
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
)

func checkMinimumSum(field string, sum Money, minKopecks int64) error {
	if sum.Kopecks < minKopecks {
		return fmt.Errorf("%w: %s must be at least %s UAH", ErrBelowMinimum, field, MoneyFromKopecks(minKopecks))
	}

	return nil
}

func checkProducts(products []Product) error {
	for i := range products {
		if products[i].Count < minProductCount {
			return fmt.Errorf("%w: products[%d].count must be at least %d", ErrBelowMinimum, i, minProductCount)
		}
		if err := checkMinimumSum(fmt.Sprintf("products[%d].sum", i), products[i].Sum, minProductKopecks); err != nil {
			return err
		}
	}

	return nil
}

// ValidateClientLegacy is the deprecated client validation. It
// returns the full information (full name, INN) when the client is
// found.
//
// POST /api/client/validate  (200 → ValidateClientResponse)
//
// Deprecated: use [Client.ValidateClient] (v2) for every new
// integration.
func (c *Client) ValidateClientLegacy(ctx context.Context, phone string) (*ValidateClientResponse, error) {
	if err := validatePhone(phone); err != nil {
		return nil, err
	}
	var out ValidateClientResponse
	if err := c.doJSON(ctx, "/api/client/validate",
		ValidateClientRequest{Phone: phone}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// ValidateClient checks whether the phone belongs to a monobank
// client. It returns only the found flag, with no personal data
// (unlike the deprecated version).
//
// POST /api/v2/client/validate  (200 → ValidateClientSimpleResponse)
func (c *Client) ValidateClient(ctx context.Context, phone string) (bool, error) {
	if err := validatePhone(phone); err != nil {
		return false, err
	}
	var out ValidateClientSimpleResponse
	if err := c.doJSON(ctx, "/api/v2/client/validate",
		ValidateClientRequest{Phone: phone}, &out, http.StatusOK); err != nil {
		return false, err
	}
	return out.Found, nil
}
