package installment

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/sameid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// CreateOrder creates an installment order. It returns order_id; the
// rest of the information arrives asynchronously: a callback to
// CreateOrderRequest.ResultCallback (when provided) or polling via
// [Client.OrderState].
//
// An order with the same store_order_id is idempotent — repeating
// the call returns the same order_id instead of creating a new one.
//
// An [*APIError] with a 4xx status other than 408 means the bank
// refused the order.
// After any other error from the request the outcome is unknown, and
// the order may exist. That includes a timeout,
// [ErrIncompleteResponse] (a success with a missing or blank order_id) and an
// *APIError with a 5xx status, which a gateway can return after the
// bank has done the work. The SDK sends the request once ([WithRetry] is for
// calls that only read). Repeat the call with the same store_order_id
// to get the order_id.
//
// A request that breaks a limit of the published spec, or one of the SDK's
// own rules named below, is refused and nothing is sent. The checks run in
// this order, and a request with several faults gets the error of the
// first (a nil request is [ErrNilRequest]):
//
//   - StoreOrderID: 1 to 64 characters, not only whitespace,
//     [ErrInvalidStoreOrderID];
//   - ClientPhone: + and 1 to 15 digits, [ErrEmptyPhone] or
//     [ErrInvalidPhone];
//   - TotalSum: at least 1 UAH, [ErrBelowMinimum];
//   - Invoice: a Number that is not only whitespace, a Date in the form
//     YYYY-MM-DD, a Source of [SourceInternet] or [SourceStore], and a
//     PointID of at most 50 characters, not only whitespace, in this
//     order, [ErrInvalidInvoice];
//   - AvailablePrograms: exactly one, with at least one number of parts,
//     each from 3 to 25, [ErrInvalidPrograms];
//   - Products: at least one, [ErrEmptyProducts]; then one by one, each
//     by Name (1 to 500 characters, [ErrInvalidProductName]), Count (at
//     least 1, [ErrBelowMinimum]; at most the largest int32,
//     [ErrInvalidProductCount]) and Sum (at least 0.01 UAH,
//     [ErrBelowMinimum]);
//   - ResultCallback: an absolute https URL with a host and without spaces,
//     http only on localhost or a loopback IP (see
//     [WithInsecureResultCallback]), [ErrInvalidResultCallback];
//   - AdditionalParams: a SellerPhone of the form of ClientPhone,
//     [ErrInvalidPhone]; then NDS and ExtInitialSum, not negative,
//     [ErrBelowMinimum];
//   - FinancialCompanyMerchantInfo.EDRPOUCode: only digits,
//     [ErrInvalidEDRPOUCode].
//
// Lengths are in characters, not bytes. Empty optional fields are omitted,
// and so are AdditionalParams and FinancialCompanyMerchantInfo with every
// field empty, except for [Program.Type]. CreateOrder sends
// "payment_installments" for an empty Type and preserves any other value.
// The caller's request is unchanged.
//
// The SDK's own rules, which the spec does not state, refuse values that
// cannot be right: a text of whitespace only names nothing, and an order
// is found again by its StoreOrderID; a ResultCallback that is no URL gets no
// callback, and over http anyone on the way reads it; an international number has at most
// 15 digits (ITU-T E.164); the spec's example of SellerPhone has the form
// of ClientPhone; NDS and ExtInitialSum are amounts, so they can be 0 but
// not less.
//
// The spec's schema gives 2 UAH
// as the minimum of total_sum and its text 1 UAH, so a TotalSum from 1
// to 1.99 UAH is sent and the bank decides. The bank also decides on
// StoreName and IBANAccount, to which the spec gives no limit.
//
// The spec documents 201 for a new order and names no status for a repeated
// store_order_id, so a 200 with an order_id is a success too.
//
// An answer with an errCode, an errorCode or an errorDescription is an error.
// When the order_id could be read, also from an answer that broke off after
// it, the result comes with the error: the order may have been created.
//
// POST /api/order/create  (201 → CreateOrderResponse)
func (c *Client) CreateOrder(ctx context.Context, in *CreateOrderRequest) (*CreateOrderResponse, error) {
	if err := c.checkOrder(in); err != nil {
		return nil, err
	}
	body := *in
	body.AvailablePrograms = slices.Clone(in.AvailablePrograms)
	for i := range body.AvailablePrograms {
		if body.AvailablePrograms[i].Type == "" {
			body.AvailablePrograms[i].Type = "payment_installments"
		}
	}
	if p := body.AdditionalParams; p != nil && *p == (CreateAdditionalParams{}) {
		body.AdditionalParams = nil
	}
	if m := body.FinancialCompanyMerchantInfo; m != nil && *m == (FinancialCompanyMerchantInfo{}) {
		body.FinancialCompanyMerchantInfo = nil
	}
	var out createdOrder
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(noretry.With(ctx), "/api/order/create", &body, &out, http.StatusCreated, http.StatusOK); err != nil {
		if !isBlank(out.OrderID) {
			return &CreateOrderResponse{OrderID: out.OrderID}, mayBeDone(err)
		}

		return nil, mayBeDone(err)
	}
	if isBlank(out.OrderID) {
		if out.Message != "" {
			// The bank says why there is no order.
			return nil, mayBeDone(incomplete(seen, "order_id", "no order_id: "+banktext.Line(string(out.Message))))
		}

		return nil, mayBeDone(incomplete(seen, "order_id", "no order_id"))
	}

	return &CreateOrderResponse{OrderID: out.OrderID}, nil
}

// OrderState returns the order's current state.
// IN_PROCESS/WAITING_FOR_STORE_CONFIRM is the moment to call
// [Client.ConfirmOrder] after handing over the goods. All FAIL/*
// states are terminal. A missing or blank order_id or state gives
// [ErrIncompleteResponse], and so does an answer about another order_id, here
// and in [Client.ConfirmOrder] and [Client.RejectOrder]. An order_sub_state or
// a message that is not text is empty.
//
// The order of a QR cart appears only when the client scans the code; see
// [Client.CreateQRCartWithResponse].
//
// POST /api/order/state  (200 → OrderStateInfo)
func (c *Client) OrderState(ctx context.Context, orderID string) (*OrderStateInfo, error) {
	return c.stateCall(ctx, "/api/order/state", orderID)
}

// stateCall is the shared body of the three endpoints that answer with
// an [OrderStateInfo]. An answer about another order is refused.
func (c *Client) stateCall(ctx context.Context, path, orderID string) (*OrderStateInfo, error) {
	if isBlank(orderID) {
		return nil, ErrEmptyOrderID
	}
	var out stateWire
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(ctx, path,
		RequestWithOrderIdentifier{OrderID: orderID}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if isBlank(out.OrderID) {
		return nil, incomplete(seen, "order_id", "no order_id")
	}
	if isBlank(string(out.State)) {
		return nil, incomplete(seen, "state", "no state")
	}
	if !sameid.Equal(out.OrderID, orderID) {
		seen.Drop()

		return nil, fmt.Errorf("%w: the answer has another order_id", ErrIncompleteResponse)
	}

	return out.info(), nil
}

// mayHaveWorked reports whether err, of a call that changes something, leaves
// open that the bank did it: the answer was lost, cannot be used or is not a
// refusal.
func mayHaveWorked(err error) bool {
	var answer *APIError
	var none noAnswer

	return errors.Is(err, ErrIncompleteResponse) || errors.As(err, &answer) && unclear(answer.StatusCode) ||
		errors.As(err, &none) && !notsent.IsNotSent(err)
}

// mayBeDone adds to err, of a call that creates or cancels something, that the
// bank may have done it.
func mayBeDone(err error) error {
	if !mayHaveWorked(err) {
		return err
	}

	return notsent.Openf("%w; the operation may have been done", err)
}

// readBeforeRepeat adds to the error of a call that changes an order, if it
// [mayHaveWorked], that the bank may have done the work, so that a caller
// who sees only the text does not repeat the call. Other errors are
// returned as they are.
func readBeforeRepeat(err error, done string) error {
	if !mayHaveWorked(err) {
		return err
	}

	return notsent.Openf("%w; the bank may have %s before repeating", err, done)
}

// ConfirmOrder confirms that the goods have been handed over — this
// activates the installment plan. Call in response to a
// WAITING_FOR_STORE_CONFIRM state.
//
// Hand the goods over only when [Client.OrderState] says so
// ([OrderStateInfo.IsWaitingForStoreConfirm]), and take the plan as active
// only when [OrderStateInfo.IsPaid] of this answer is true: a nil error alone
// says neither, and SUCCESS is also the state of a returned order. An answer
// about another order_id is [ErrIncompleteResponse].
//
// An [*APIError] with a 4xx status other than 408 means the bank
// refused the call.
// After any other error from the request the outcome is unknown, and
// the plan may already be active. That includes a timeout,
// [ErrIncompleteResponse] and an *APIError with a 5xx status, which a
// gateway can return after the bank has done the work. Do not repeat the
// call before reading the order's state with [Client.OrderState].
//
// POST /api/order/confirm  (200 → OrderStateInfo)
func (c *Client) ConfirmOrder(ctx context.Context, orderID string) (*OrderStateInfo, error) {
	out, err := c.stateCall(noretry.With(ctx), "/api/order/confirm", orderID)

	return out, readBeforeRepeat(err, "confirmed the order: read its state with OrderState")
}

// RejectOrder cancels the order from the merchant's side (for
// example, the goods are out of stock). Allowed before the goods are
// handed over. The order is cancelled when the state of the answer says so. An
// answer about another order_id is [ErrIncompleteResponse].
//
// An [*APIError] with a 4xx status other than 408 means the bank
// refused the call.
// After any other error from the request the outcome is unknown, and
// the order may already be cancelled. That includes a timeout,
// [ErrIncompleteResponse] and an *APIError with a 5xx status, which a
// gateway can return after the bank has done the work. Do not repeat the
// call before reading the order's state with [Client.OrderState].
//
// POST /api/order/reject  (200 → OrderStateInfo)
func (c *Client) RejectOrder(ctx context.Context, orderID string) (*OrderStateInfo, error) {
	out, err := c.stateCall(noretry.With(ctx), "/api/order/reject", orderID)

	return out, readBeforeRepeat(err, "cancelled the order: read its state with OrderState")
}

// ReturnOrder records a return of goods (full or partial).
// ReturnMoneyToCard: true sends the money back to the client's card;
// false means the client collects cash at the store.
//
// An [*APIError] with a 4xx status other than 408 means the bank
// refused the return.
// After any other error from the request the outcome is unknown, and
// the return may already have been made. That includes a timeout,
// [ErrIncompleteResponse] and an *APIError with a 5xx status, which a
// gateway can return after the bank has done the work. A repeat may
// refund twice, so do not repeat the call automatically. Entries of
// OrderShortInfo.ReverseList (from [Client.OrderData]) carry no
// store_return_id, only a sum and a time, so compare their number and
// sums with the returns you have recorded. If you do repeat, send the
// same StoreReturnID: the spec calls it the store's unique return id,
// though it does not say the bank deduplicates on it.
//
// The spec documents one value of ReturnResponse.Status, "OK"
// (success), and gives refusals as 4xx answers; it does not say
// whether a 200 can carry anything else. A 200 with any other Status is
// [ErrIncompleteResponse], and the answer comes beside the error, which has
// the bank's status and message: the return may have been accepted, so the
// outcome is unknown, as above. A 200 without a Status, or with a blank one,
// is the same error without a result.
// AdditionalParams without NDS is left out of the request.
//
// A request that breaks one of these rules is refused and nothing is sent.
// The checks run in this order, and a request with several faults gets the
// error of the first (a nil request is [ErrNilRequest]):
//
//   - OrderID: not empty or only whitespace, [ErrEmptyOrderID];
//   - StoreReturnID: not empty or only whitespace, [ErrEmptyStoreReturnID];
//   - Sum: at least 1 UAH, [ErrBelowMinimum];
//   - AdditionalParams.NDS, when set: not negative, [ErrBelowMinimum].
//
// The spec requires both ids and gives the minimum of Sum. The SDK's own
// rules, which the spec does not state, are that whitespace counts as empty
// and that NDS, an amount, can be 0 but not less. That OrderID is a UUID is
// left to the bank.
//
// POST /api/order/return  (200 → ReturnResponse)
func (c *Client) ReturnOrder(ctx context.Context, in *ReturnRequest) (*ReturnResponse, error) {
	if err := checkReturn(in); err != nil {
		return nil, err
	}
	body := *in
	if p := body.AdditionalParams; p != nil && *p == (ReturnAdditionalParams{}) {
		body.AdditionalParams = nil
	}
	const done = "made the return: read the order with OrderData"
	var out returnWire
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	err := c.doJSON(noretry.With(ctx), "/api/order/return", &body, &out, http.StatusOK)
	if err == nil && isBlank(string(out.Status)) {
		err = incomplete(seen, "status", "no status")
	}
	if err != nil {
		return nil, readBeforeRepeat(err, done)
	}
	answer := &ReturnResponse{Status: string(out.Status)}
	if out.Status != "OK" {
		seen.Drop()
		err = fmt.Errorf("%w: status %s", ErrIncompleteResponse, banktext.Line(string(out.Status)))
		if out.Message != "" {
			err = fmt.Errorf("%w: %s", err, banktext.Line(string(out.Message)))
		}

		return answer, readBeforeRepeat(err, done)
	}

	return answer, nil
}

// OrderInfo is a deprecated version of OrderData. In new
// integrations use [Client.OrderData].
//
// POST /api/order/info  (200 → OrderShortInfo)
//
// Deprecated: use [Client.OrderData].
func (c *Client) OrderInfo(ctx context.Context, orderID string) (*OrderShortInfo, error) {
	return c.recordCall(ctx, "/api/order/info", orderID)
}

// recordCall is the shared body of the two endpoints that answer with an
// [OrderShortInfo]. The spec requires no field of it, and an order from a
// channel that a create request cannot name ([SourceMarketplace],
// [SourceCheckout]) may have no store_order_id, so only an answer without
// any known field is refused.
func (c *Client) recordCall(ctx context.Context, path, orderID string) (*OrderShortInfo, error) {
	if isBlank(orderID) {
		return nil, ErrEmptyOrderID
	}
	var out orderWire
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(ctx, path,
		RequestWithOrderIdentifier{OrderID: orderID}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	info, lost := out.read()
	if !hasField(reflect.ValueOf(info)) {
		return nil, incomplete(seen, "total_sum", "no order fields")
	}
	if err := lost.err(); err != nil {
		return info, seen.Rows(rowerr.Nested(err))
	}

	return info, nil
}

// hasField reports whether v, an answer or a part of one, has any field set. A
// string of whitespace only counts as missing.
func hasField(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer:
		return !v.IsNil() && hasField(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if hasField(v.Field(i)) {
				return true
			}
		}

		return false
	case reflect.String:
		return !isBlank(v.String())
	default:
		return !v.IsZero()
	}
}

// OrderData returns detailed information about an order, including
// the return list and the masked card. A response in which every
// field of OrderShortInfo is missing, zero or whitespace only is
// [ErrIncompleteResponse],
// here and in [Client.OrderInfo]. Any one of them may be missing and is
// then zero, StoreOrderID included: a TotalSum of 0 can mean that the
// response had none. A field of an odd type is empty too, except total_sum:
// one that cannot be read is an error without a result.
//
// A return in ReverseList whose sum is missing or cannot be read is left out.
// The error, an ErrIncompleteResponse too, names it by its position, counting
// from 1, and comes beside the order with the other returns. So does the error of
// a reverse_list that is not a list. The order is not whole then, so neither has
// a [monobank.RowError]: do not count or add up the returns.
//
// An [*APIError] may have an empty Message, here and in
// [Client.CheckPaid]: decide by its StatusCode.
//
// POST /api/order/data  (200 → OrderShortInfo)
func (c *Client) OrderData(ctx context.Context, orderID string) (*OrderShortInfo, error) {
	return c.recordCall(ctx, "/api/order/data", orderID)
}

// CheckPaid reports whether the client has fully paid the order and
// whether the bank can refund the money to the card on a return. A
// response without fully_paid is [ErrIncompleteResponse], so false there
// means that the bank said so. BankCanReturnMoneyToCard is an addition
// to that answer: it is false also when the response leaves it out or has
// something else than true or false there.
//
// POST /api/order/check/paid  (200 → CheckInstallmentsResponse)
func (c *Client) CheckPaid(ctx context.Context, orderID string) (*CheckInstallmentsResponse, error) {
	if isBlank(orderID) {
		return nil, ErrEmptyOrderID
	}
	// A pointer tells a fully_paid that was not sent from false.
	var out struct {
		FullyPaid                *bool      `json:"fully_paid"`
		BankCanReturnMoneyToCard soft[bool] `json:"bank_can_return_money_to_card"`
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.doJSON(ctx, "/api/order/check/paid",
		RequestWithOrderIdentifier{OrderID: orderID}, &out, http.StatusOK); err != nil {
		return nil, err
	}
	if out.FullyPaid == nil {
		return nil, incomplete(seen, "fully_paid", "no fully_paid")
	}

	return &CheckInstallmentsResponse{
		FullyPaid:                *out.FullyPaid,
		BankCanReturnMoneyToCard: out.BankCanReturnMoneyToCard.v,
	}, nil
}
