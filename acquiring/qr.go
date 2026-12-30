package acquiring

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// QRList lists every QR cash desk for this merchant. AmountType is
// the amount-entry mode: "merchant" (the merchant sets the amount —
// via [Client.CreateInvoice] with QrID), "client" (the client enters
// it), "fix" (a fixed amount).
// https://monobank.ua/api-docs/acquiring/methods/qr/get--api--merchant--qr--list
//
// A slog JSON handler writes this slice as wire JSON. To keep the
// mask, log individual elements or just the count.
func (c *Client) QRList(ctx context.Context) ([]QR, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/api/merchant/qr/list", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out QRList
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out.List, nil
}

// QRDetails returns the details of a single activated QR cash desk. The
// bank sends InvoiceID only while an amount is set on the desk. After a lost
// [Client.CreateInvoice] response read it before the statement; see
// [Client.QRResetAmount].
// https://monobank.ua/api-docs/acquiring/methods/qr/get--api--merchant--qr--details
//
// An empty or blank qrID returns [ErrEmptyID] before the request.
func (c *Client) QRDetails(ctx context.Context, qrID string) (*QRDetails, error) {
	if blankID(qrID) {
		return nil, emptyID("qrID")
	}
	q := url.Values{}
	q.Set("qrId", qrID)
	uri := "/api/merchant/qr/details?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out QRDetails
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// QRResetAmount removes the payment amount currently set on a QR cash
// desk — handy when the amount was set by mistake, or the client did
// not pay and the desk needs to be released. The docs do not restrict
// it by AmountType. If the amount is already being paid, the bank
// rejects the reset with 400 [CodeOrderInProgress].
//
// A [Client.CreateInvoice] with QrID whose response was lost may have set
// the amount, and a buyer who scans the printed code can pay it. Before
// sending again, call [Client.QRDetails], and only then the statement: read
// in the other order, a payment made between the two reads shows in neither.
//   - It shows an InvoiceID, and [Client.InvoiceStatus] of it shows your
//     Reference: keep that invoice. Or reset the amount, invalidate the
//     invoice with [Client.RemoveInvoice] and check with InvoiceStatus
//     that it was not paid, before you create a new one. The docs do not
//     say that a reset makes the invoice unpayable.
//   - The reset returns [CodeOrderInProgress]: create no other invoice,
//     follow that InvoiceID with InvoiceStatus.
//   - No InvoiceID: this does not prove that the request was lost, the
//     buyer may have paid already. Look at every row of
//     [Client.Statement] with your Reference and skip those with
//     [StatusFailure]: each tells only about its own invoice, and another
//     one may still be payable. Only [StatusSuccess] is a payment; follow
//     [StatusHold] and [StatusProcessing] by their InvoiceID.
//   - Nothing on the desk and in the statement, or one of the reads failed
//     and the other shows nothing: the result is unknown, not "not found".
//     Do not issue again, check both later.
//
// https://monobank.ua/api-docs/acquiring/methods/qr/post--api--merchant--qr--reset-amount
//
// An empty or blank qrID returns [ErrEmptyID] before the request.
func (c *Client) QRResetAmount(ctx context.Context, qrID string) error {
	if blankID(qrID) {
		return emptyID("qrID")
	}
	body, err := json.Marshal(ResetAmountRequest{QrID: qrID})
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/api/merchant/qr/reset-amount", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.c.Do(req, nil, http.StatusOK)
}
