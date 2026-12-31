package installment

import (
	"context"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// QRCartIdentifierResponse is the 201 body of POST /api/v1/qr/cart.
//
// ID is the cart's identifier, and per the docs it is also the
// order_id of the order created once the client scans the QR code:
// use it with [Client.OrderState] and to match incoming callbacks.
// There is no separate request to inspect a QR cart.
type QRCartIdentifierResponse struct {
	ID string `json:"id"`
}

// CreateQRCartWithResponse puts a cart of goods behind one of the
// store's QR codes, for the client to scan in the Mono app, and
// returns the cart's id. Unlike [Client.CreateOrder] the request
// carries no phone number and no program list — the documented
// schema has no field for either.
//
// https://monobank.ua/api-docs/chast/servisy/qr-koshyk/post--api--v1--qr--cart
//
// How the QR flow differs from [Client.CreateOrder], per the docs:
//
//   - The returned ID is the order_id. The order appears when the
//     client scans the code, and until then [Client.OrderState] returns
//     404 — that is expected. The stage environment gave a 400 for the ID
//     of a new cart (seen on 2026-12-24); the spec names only the 404.
//   - No [Client.ConfirmOrder] call is needed: the order is confirmed
//     automatically, and no WAITING_FOR_STORE_CONFIRM callback is sent.
//     Hand the goods over at SUCCESS/ACTIVE, when [OrderStateInfo.IsPaid]
//     is true.
//   - The cart lives 15 minutes. If the code is not scanned, a
//     FAIL/CONFIRM_TIME_EXPIRED callback ([SubConfirmTimeExpired]) is
//     sent. If the client scanned it but did not confirm within 15
//     minutes, no callback is sent at all, so poll
//     [Client.OrderState] until a final state.
//   - The sandbox checks only the signature and the form of the request;
//     it does not reproduce a cart. Test the flow on [BaseURLStage].
//
// Errors worth handling separately: 400 (malformed request, or the
// qr_id does not belong to this store), 401 (invalid signature),
// 403 (the store has been switched off by the bank), 409 (the
// store_order_id was already used — even for a cancelled cart — or
// the QR code already has an active cart).
//
// An [*APIError] with a 4xx status other than 408 means the bank
// refused this request. After any other error from the request the outcome
// is unknown, and the cart may be attached to the QR code. That includes a
// timeout, [ErrIncompleteResponse] (a 201 with a missing or blank id) and
// an *APIError with a 5xx status, which a gateway can return after the bank
// has done the work. Do not repeat the call: if the cart exists, the repeat
// gets 409, and there is no request that looks its id up. Cancel it by the
// same qr_id with [Client.CancelQRCart] and create a new cart with a new
// store_order_id. A client who scanned the code before the cancellation can
// still complete that purchase.
//
// The following is refused before sending; the nil UUID,
// whitespace-only text and the form of ResultCallback are the SDK's own
// rule, the rest is what the spec states. The checks run in this order, the products one by one,
// and a request with several faults gets the error of the first:
//
//   - a QRID that is empty or only whitespace: [ErrEmptyQRID];
//   - a StoreOrderID that is not a UUID written as 8-4-4-4-12
//     hexadecimal digits with hyphens, in either case, or is the nil
//     UUID: [ErrInvalidStoreOrderID];
//   - a ResultCallback that is empty or only whitespace:
//     [ErrEmptyResultCallback]. One that is not an absolute https URL with a
//     host and without spaces (http only on localhost or a loopback IP, see
//     [WithInsecureResultCallback]): [ErrInvalidResultCallback];
//   - no Products: [ErrEmptyProducts];
//   - a product whose Name is empty, only whitespace or longer than 500
//     characters: [ErrInvalidProductName];
//   - a product with a Count below 1 ([ErrBelowMinimum]) or over the
//     largest int32 ([ErrInvalidProductCount]), or a Sum below 0.01
//     UAH ([ErrBelowMinimum]).
//
// An answer with an errCode, an errorCode or an errorDescription is an error.
// When the id could be read, also from an answer that broke off after it, the
// result comes with the error: the cart may have been created.
//
// POST /api/v1/qr/cart  (201 → QRCartIdentifierResponse)
func (c *Client) CreateQRCartWithResponse(ctx context.Context, in *CreateQRCartRequest) (*QRCartIdentifierResponse, error) {
	if err := c.checkQRCart(in); err != nil {
		return nil, err
	}
	var out createdCart
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(noretry.With(ctx), "/api/v1/qr/cart", in, &out, http.StatusCreated); err != nil {
		if !isBlank(out.ID) {
			return &QRCartIdentifierResponse{ID: out.ID}, mayBeDone(err)
		}

		return nil, mayBeDone(err)
	}
	if isBlank(out.ID) {
		return nil, mayBeDone(incomplete(seen, "id", "no id"))
	}

	return &QRCartIdentifierResponse{ID: out.ID}, nil
}

// CreateQRCart puts a cart of goods behind one of the store's QR
// codes and discards the cart id the bank returns.
//
// Deprecated: use [Client.CreateQRCartWithResponse] — the returned id
// is the order_id needed for [Client.OrderState] and for matching
// callbacks, and this method throws it away. It refuses the same
// requests before sending.
func (c *Client) CreateQRCart(ctx context.Context, in *CreateQRCartRequest) error {
	if err := c.checkQRCart(in); err != nil {
		return err
	}
	// The body is not decoded, so a 201 the SDK cannot parse still
	// counts as success here, as it always has.
	return mayBeDone(c.doJSON(noretry.With(ctx), "/api/v1/qr/cart", in, nil, http.StatusCreated))
}

// CancelQRCart clears the cart currently attached to the QR code and
// frees the code for a new cart. Per the docs, if the client has
// already scanned the code, the purchase continues regardless; if a
// SUCCESS/ACTIVE callback arrives after the cancellation and the
// goods were not handed over, issue a refund with
// [Client.ReturnOrder].
//
// Errors: 400 (the qr_id does not belong to this store), 401
// (invalid signature). A qrID that is empty or only whitespace is
// [ErrEmptyQRID], and nothing is sent.
//
// https://monobank.ua/api-docs/chast/servisy/qr-koshyk/post--api--v1--qr--cart--cancel
//
// POST /api/v1/qr/cart/cancel  (200, no body)
func (c *Client) CancelQRCart(ctx context.Context, qrID string) error {
	if isBlank(qrID) {
		return ErrEmptyQRID
	}
	return mayBeDone(c.doJSON(noretry.With(ctx), "/api/v1/qr/cart/cancel",
		CancelQRCartRequest{QRID: qrID}, nil, http.StatusOK, http.StatusNoContent))
}
