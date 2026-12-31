package acquiring

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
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

	return readList(c, req, askedFor{}, fieldList, true, func(rows []QR) *QRList { return &QRList{List: rows} })
}

// QRDetails returns the details of a single activated QR cash desk. The
// bank sends InvoiceID only while an amount is set on the desk. If that is
// not your invoice, do not reset its amount.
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

	return fetch(c, req, askedFor{field: "qrId", id: qrID}, func(o object) (*QRDetails, error) {
		o.withoutOddCurrency()
		out, bad := decode[QRDetails](o)
		if err := o.need(bad, "shortQrId"); err != nil {
			return nil, err
		}
		// Left empty, any of these would say that no amount is set.
		if err := unreadable(bad, fieldInvoiceID, fieldAmount); err != nil {
			return nil, err
		}
		if err := o.optionalCurrency(); err != nil {
			return nil, err
		}

		return &out, nil
	})
}

// QRResetAmount removes the payment amount currently set on a QR cash
// desk — handy when the amount was set by mistake, or the client did
// not pay and the desk needs to be released. The docs do not restrict
// it by AmountType. If the amount is already being paid, the bank
// rejects the reset with 400 [CodeOrderInProgress].
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// a repeat could remove an amount set on the desk in between.
//
// After a lost [Client.CreateInvoice] response the desk may show your
// invoice: [Client.InvoiceStatus] of its InvoiceID has your Reference, amount and
// currency. Keep it, or reset the amount and close the invoice, see "Unknown outcomes" in
// the package documentation: the docs do not say that a reset makes it
// unpayable. After [CodeOrderInProgress] create no other invoice, follow
// that one.
//
// https://monobank.ua/api-docs/acquiring/methods/qr/post--api--merchant--qr--reset-amount
//
// An empty or blank qrID returns [ErrEmptyID] before the request.
func (c *Client) QRResetAmount(ctx context.Context, qrID string) error {
	if blankID(qrID) {
		return emptyID("qrID")
	}
	body, err := reqtext.Marshal(ResetAmountRequest{QrID: qrID}, "acquiring", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/qr/reset-amount", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.sendWrite(req, askedFor{field: "qrId", id: qrID})
}
