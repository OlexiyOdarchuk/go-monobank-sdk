package installment

import (
	"context"
	"net/http"
	"reflect"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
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
//   - Invoice.Number, when set: not only whitespace, [ErrInvalidInvoice];
//   - Invoice.Date, when set: a real YYYY-MM-DD date, [ErrInvalidInvoice].
//
// The spec requires only OrderID. Invoice is optional and so are both its
// fields: an empty one is left out of the request, so an invoice may have
// only a Date, and an invoice with neither is left out as a whole. That
// whitespace names no order and no invoice is the SDK's own rule. The bank
// checks whether OrderID is a UUID.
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
	return c.doPDF(ctx, "/api/order/guarantee/letter", letterBody(in))
}

// letterBody returns in without an invoice that says nothing.
func letterBody(in *OrderDataRequest) OrderDataRequest {
	body := *in
	if body.Invoice != nil && *body.Invoice == (OrderDataRequestInvoice{}) {
		body.Invoice = nil
	}

	return body
}

// GuaranteeLetterData returns structured data so the merchant can
// generate the guarantee letter themselves (XML/PDF on the merchant
// side). The request is checked as in [Client.GuaranteeLetterPDF].
//
// The texts of the letter are returned as the bank sent them, because its
// signature covers them: a number in place of a text is the text of that
// number. Decoding an [OrderData] yourself does not do that: outside [Invoice]
// and [Bank] such a number is then an error. An amount that is not an exact
// number of kopecks does not fail the letter; see [Invoice.InvoiceAmountRaw].
// A letter without any field of the spec is [ErrIncompleteResponse].
//
// POST /api/order/data/for/guarantee/letter  (200 → OrderData)
//
// Deprecated: use [Client.GuaranteeLetterDataV2].
func (c *Client) GuaranteeLetterData(ctx context.Context, in *OrderDataRequest) (*OrderData, error) {
	if err := checkLetter(in); err != nil {
		return nil, err
	}
	return c.letterData(ctx, "/api/order/data/for/guarantee/letter", in)
}

// GuaranteeLetterDataV2 is the version 2 of GuaranteeLetterData: it
// returns the same [OrderData] structure but with contract_number
// and contract_date additionally populated in Header. Use
// [OrderData.SignedString] to rebuild the string the bank's
// Expansion.Sign covers. The request is checked as in
// [Client.GuaranteeLetterPDF], and the values are read as in
// [Client.GuaranteeLetterData].
//
// POST /api/v2/order/data/for/guarantee/letter  (200 → OrderData)
func (c *Client) GuaranteeLetterDataV2(ctx context.Context, in *OrderDataRequest) (*OrderData, error) {
	if err := checkLetter(in); err != nil {
		return nil, err
	}
	return c.letterData(ctx, "/api/v2/order/data/for/guarantee/letter", in)
}

// letterData is the shared body of the two calls that answer with an
// [OrderData]. The spec requires no field of it.
func (c *Client) letterData(ctx context.Context, path string, in *OrderDataRequest) (*OrderData, error) {
	var out OrderData
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(ctx, path, letterBody(in), asLetter(&out), http.StatusOK); err != nil {
		return nil, err
	}
	if !hasField(reflect.ValueOf(&out)) {
		return nil, incomplete(seen, "header", "no field of the letter")
	}

	return &out, nil
}
