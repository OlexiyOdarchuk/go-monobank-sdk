package installment

import (
	"context"
	"net/http"
)

// GuaranteeLetterPDF returns the guarantee letter for an order, as the
// bank sent it: a PDF, or a CMS-signed PDF (a DER SignedData envelope
// with the PDF inside). The envelope is not opened and its signature
// is not verified. [ExtractPDF] gets the PDF out of either.
//
// A request that breaks one of these rules is refused and nothing is sent.
// The checks run in this order, and a request with several faults gets the
// error of the first (a nil request is [ErrNilRequest]):
//
//   - OrderID: not empty or only whitespace, [ErrEmptyOrderID];
//   - Invoice.Number, when Invoice is set: not empty or only whitespace,
//     [ErrInvalidInvoice].
//
// The invoice is optional: leave Invoice nil for a letter without one. The
// spec requires OrderID and a number of at least one character. The SDK's
// own rules are that whitespace counts as empty and that an invoice needs
// its number, so one with only a Date is refused too. That OrderID is a UUID
// and the form of Invoice.Date are left to the bank.
//
// A letter longer than [MaxPDFResponseBytes] is [ErrResponseTooLarge].
// A 200 whose body begins like neither of the two, for example a
// proxy's HTML page, is [ErrIncompleteResponse].
//
// POST /api/order/guarantee/letter  (200 → application/pdf)
func (c *Client) GuaranteeLetterPDF(ctx context.Context, in *OrderDataRequest) ([]byte, error) {
	if err := checkLetter(in); err != nil {
		return nil, err
	}
	return c.doPDF(ctx, "/api/order/guarantee/letter", in)
}

// GuaranteeLetterData returns structured data so the merchant can
// generate the guarantee letter themselves (XML/PDF on the merchant
// side). The request is checked as in [Client.GuaranteeLetterPDF].
//
// POST /api/order/data/for/guarantee/letter  (200 → OrderData)
//
// Deprecated: use [Client.GuaranteeLetterDataV2].
func (c *Client) GuaranteeLetterData(ctx context.Context, in *OrderDataRequest) (*OrderData, error) {
	if err := checkLetter(in); err != nil {
		return nil, err
	}
	var out OrderData
	if err := c.doJSON(ctx, "/api/order/data/for/guarantee/letter", in, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// GuaranteeLetterDataV2 is the version 2 of GuaranteeLetterData: it
// returns the same [OrderData] structure but with contract_number
// and contract_date additionally populated in Header. Use
// [OrderData.SignedString] to rebuild the string the bank's
// Expansion.Sign covers. The request is checked as in
// [Client.GuaranteeLetterPDF].
//
// POST /api/v2/order/data/for/guarantee/letter  (200 → OrderData)
func (c *Client) GuaranteeLetterDataV2(ctx context.Context, in *OrderDataRequest) (*OrderData, error) {
	if err := checkLetter(in); err != nil {
		return nil, err
	}
	var out OrderData
	if err := c.doJSON(ctx, "/api/v2/order/data/for/guarantee/letter", in, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
