package acquiring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
)

// ErrNilRequest is returned from mutating endpoints when a nil body
// is passed.
var ErrNilRequest = errors.New("acquiring: request body is nil")

// ErrInvalidAmount is returned before any request is sent, so no money
// moved:
//   - by [Client.CancelInvoice] when Amount is negative (zero means the
//     whole amount there);
//   - by [Client.CreateInvoice] when Amount is negative, whatever the
//     PaymentType; when PaymentType is empty, [PaymentDebit] or
//     [PaymentHold] and Amount is zero; and when PaymentType is
//     [PaymentVerification] and Amount is not zero. The bank refuses
//     zero for debit and hold, and any other amount for verification.
//     A PaymentType this SDK does not know is checked only for a
//     negative Amount, since the bank may add types;
//   - by [Client.FinalizeInvoice] when Amount is zero or negative: the
//     spec requires it;
//   - by [Client.SubscriptionEdit] when RefundAmount is negative (zero
//     means no refund);
//   - by [Client.CancelInvoicePartial], [Client.FinalizeInvoicePartial],
//     [Client.PaymentDirect], [Client.SyncPayment],
//     [Client.WalletPayment], [Client.SubscriptionCreate],
//     [Client.POSTransactionCancel] and
//     [Client.POSTransactionCancelWithResponse] when Amount is zero or
//     negative: the docs give a zero amount no meaning on those
//     endpoints.
var ErrInvalidAmount = errors.New("acquiring: invalid amount")

// ErrInvalidPaymentType is returned before any request is sent, by
// [Client.PaymentDirect] and [Client.WalletPayment], when PaymentType is
// [PaymentVerification]. The spec lists only debit and hold for
// paymentType on those endpoints. Any other value, including one this
// SDK does not know, is sent as is, since the bank may add types. The
// text of the error names the field, not a value.
var ErrInvalidPaymentType = errors.New("acquiring: invalid payment type")

// CreateInvoice creates a new invoice and returns its id and the URL
// to show the client (Mono's checkout page). PaymentType selects the
// scenario: PaymentDebit captures immediately, PaymentHold
// authorizes followed by [Client.FinalizeInvoice]. A client in
// [ModeTest] refuses a basket with split lines; see [ErrTestMode].
//
// A negative Amount is never sent. Amount is also checked against
// PaymentType before any request is built, because the bank refuses
// zero for an empty PaymentType, [PaymentDebit] and [PaymentHold], and
// any amount other than zero for [PaymentVerification]. Each of these
// returns [ErrInvalidAmount] and nothing is sent. A PaymentType this
// SDK does not know is checked only for a negative Amount, since the
// bank may add types.
//
// The limits that the spec states are checked too, and the first fault
// gives the error, after ErrInvalidAmount and ErrTestMode, in this order:
//
//   - [ErrSaveCardRequired]: a PaymentVerification without
//     SaveCardData.SaveCard set to true;
//   - [ErrDestinationTooLong] and [ErrCommentTooLong]: over 280 characters;
//   - [ErrTooManyMetadata]: over 10 entries;
//   - [ErrInvalidDiscount]: a Value that the spec does not allow, first in
//     MerchantPaymInfo.Discounts, then in the basket lines;
//   - [ErrInvalidRequest]: a Currency that is neither 0 nor 1 to 999, or a
//     negative Validity.
//
// Three rules of the docs are not checked, since the bank may relax them:
// PaymentHold works only with Currency 980 (UAH), a QR cash desk (QrID)
// takes only PaymentDebit, and WithAppURL is not supported with QrID or
// for PaymentVerification.
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--create
//
// An invoice in EUR or USD: monobank is reported to settle it in hryvnias, so
// its status, its webhooks, its row in the statement and its refunds may be in
// UAH. That was said in monobank's developer chat (noted 2026-12-17), and the
// specs do not say it. Store the amount and the currency you asked for, and do
// not expect the same ones back.
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
// After a lost response see "Unknown outcomes" in the package
// documentation: with QrID a buyer may already be able to pay the lost
// invoice.
//
// An answer with an errCode, an errorCode or an errorDescription is an error.
// If it has the invoiceId or the pageUrl too, the result comes with the error:
// something may have been created.
func (c *Client) CreateInvoice(ctx context.Context, in *CreateInvoiceRequest) (*CreateInvoiceResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := checkInvoiceAmount(in.PaymentType, in.Amount); err != nil {
		return nil, err
	}
	if err := c.guardSplitLines("CreateInvoice", in.MerchantPaymInfo); err != nil {
		return nil, err
	}
	if err := checkVerification(in.PaymentType, in.SaveCardData); err != nil {
		return nil, err
	}
	if err := checkOrderData(in.MerchantPaymInfo); err != nil {
		return nil, err
	}
	if err := checkCurrencyAndValidity("CreateInvoiceRequest", in.Currency, in.Validity); err != nil {
		return nil, err
	}
	body, err := marshalOrder(in, in.MerchantPaymInfo)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/invoice/create", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, new(CreateInvoiceResponse), askedFor{}, fieldInvoiceID, fieldPageURL)
}

// InvoiceStatus returns the invoice's current state: status (created
// / processing / hold / success / failure / reversed / expired),
// card and payment-system details, and the refund history.
//
// The docs position it as a resynchronization tool: "do not use the
// service as the main mechanism for checking an invoice's status after
// an operation" — prefer webhooks, and call this when you suspect you
// missed one (see also [Client.PollInvoice]).
//
// An answer about another invoice is an error, and nothing comes with it.
//
// If an entry of the refund history cannot be read, the state comes with
// the other entries and an error that names the entry: do not decide on a refund
// by it. The invoice is not whole then, so the error has no [monobank.RowError].
// Without
// a readable ID, status, amount or currency the error comes with whatever
// was read. An errCode without an invoiceId is a refusal of the bank, a
// [*monobank.APIError].
// https://monobank.ua/api-docs/acquiring/methods/ia/get--api--merchant--invoice--status
//
// An empty or blank invoiceID returns [ErrEmptyID] before the request.
func (c *Client) InvoiceStatus(ctx context.Context, invoiceID string) (*InvoiceStatusResponse, error) {
	if blankID(invoiceID) {
		return nil, emptyID("invoiceID")
	}
	q := url.Values{}
	q.Set("invoiceId", invoiceID)
	req, err := http.NewRequestWithContext(errcode.Data(ctx), http.MethodGet,
		"/api/merchant/invoice/status?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	out, err := fetch(c, req, askedFor{field: fieldInvoiceID, id: invoiceID}, readInvoice, fieldCancelList)
	// Without the ID an errCode is a refusal. The state beside it is not lost.
	if o := beside(err); o != nil && blankID(o.text(fieldInvoiceID)) && errcode.DataBeside(req.Context(), refusedBody(err)) {
		out = new(InvoiceStatusResponse)
		_, lost := decodeInvoiceOr(refusedBody(err), o, out)
		err = both(err, lost)
	}

	return out, err
}

// CancelInvoice refunds a paid invoice in full. For an amount your code
// computed always use [Client.CancelInvoicePartial]. Leave Amount zero, and
// it stays off the wire, which the docs define as a full refund. For a
// partial refund use [Client.CancelInvoicePartial], which refuses a
// zero amount; here a bug that computes a partial amount of 0 refunds
// everything.
//
// Give every attempt its own new ExtRef, stored before sending together
// with your own ID of the refund. A new ExtRef does not make a repeat safe:
// the bank documents no deduplication by it, so a second request can refund
// twice. When a new attempt is allowed: "Unknown outcomes" in the package
// documentation. An entry of CancelList with an ExtRef you do not know may
// be a refund made by hand.
//
// Whether the bank reverses or refunds depends on the state of the
// invoice, the amount and the day; no field of the request selects it.
// For a hold invoice that is not finalized yet, the call unblocks the
// held funds (a reverse), at any moment during the hold; after finalize
// it refunds. For a regular payment, a cancel of the whole amount on
// the day of payment (Kyiv time) is a reverse, and any other cancel,
// including a partial one, is a refund. A repeated cancel of an amount
// that is already unblocked returns an error. For cards of other banks
// the unblock may show up late, depending on the issuer.
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
// A retry layer of your own (a retrying round tripper,
// [monobank.WithHTTPDoer]) can still repeat it, and then a 4xx below
// proves nothing.
//
// What each outcome means:
//   - [ErrNilRequest], [ErrEmptyID] (an empty or blank InvoiceID) or
//     [ErrInvalidAmount] (a negative Amount): nothing was sent.
//   - nil error: that is not a refund yet, read the response Status.
//     processing means the refund was accepted and is not finished, success
//     that it is done, failure that it failed.
//   - an [*monobank.APIError] with a 4xx status other than 408:
//     the bank refused this attempt. WRONG_CANCEL_AMOUNT is for a wrong
//     amount and for a payment that was already cancelled, and does not
//     tell which: it does not prove that the money was returned. The
//     refusal says nothing about an earlier attempt whose answer was lost.
//   - any other error, a timeout, a 408 or a 5xx included: the
//     outcome is unknown. Do not resend automatically; a refund that is
//     under way may not be listed yet. Check it later with
//     [Client.InvoiceStatus].
//
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--cancel
func (c *Client) CancelInvoice(ctx context.Context, in *CancelRequest) (*CancelResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if blankID(in.InvoiceID) {
		return nil, emptyID("InvoiceID")
	}
	if in.Amount < 0 {
		return nil, fmt.Errorf("%w: CancelRequest.Amount must not be negative", ErrInvalidAmount)
	}
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/invoice/cancel", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, new(CancelResponse), askedFor{field: fieldInvoiceID, id: in.InvoiceID}, fieldStatus)
}

// FinalizeInvoice finalizes (captures) a hold invoice in full: it
// captures the previously authorized amount, given as Amount. The spec
// marks it required, and a zero or negative one returns
// [ErrInvalidAmount] before the request. For a partial capture, where
// the rest of the authorized funds is released, use
// [Client.FinalizeInvoicePartial]. Items are needed for
// fiscalization when the finalized amount differs from the original
// payment.
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
// A retry layer of your own can still repeat it, and then a 4xx below
// proves nothing.
//
// What each outcome means:
//   - [ErrNilRequest], [ErrEmptyID] (an empty or blank
//     InvoiceID) or
//     [ErrInvalidAmount] (Amount zero or negative): nothing was sent.
//   - nil error: Status success means the bank accepted the request,
//     not that the funds have been captured.
//   - an [*monobank.APIError] with a 4xx status other than 408:
//     the bank refused.
//   - any other error, a timeout, a 408 or a 5xx included: the
//     outcome is unknown. Do not resend automatically. An invoice still
//     in status hold right after the error does not prove the request
//     was lost, since an accepted request is processed later; wait and
//     call [Client.InvoiceStatus] again before deciding.
//
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--finalize
func (c *Client) FinalizeInvoice(ctx context.Context, in *FinalizeRequest) (*FinalizeResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if blankID(in.InvoiceID) {
		return nil, emptyID("InvoiceID")
	}
	if err := requirePositiveAmount("FinalizeRequest.Amount", in.Amount); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/invoice/finalize", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, new(FinalizeResponse), askedFor{field: fieldInvoiceID, id: in.InvoiceID}, fieldStatus)
}

// CancelInvoicePartial refunds part of a paid invoice: exactly in.Amount,
// in minor units. Unlike [Client.CancelInvoice], it never leaves the
// amount off the wire, so it cannot turn into a full refund: a zero or
// negative Amount returns [ErrInvalidAmount] and nothing is sent. It
// calls the same endpoint as CancelInvoice, and the same rules apply: a
// new ExtRef for every attempt, and a new attempt only as described for
// CancelInvoice. For a split-scheme invoice give Items with
// SplitReceiverID (see [CancelItem]).
//
// The request names no currency, and for an invoice in EUR or USD the docs do
// not say which one Amount is in. It may be UAH: monobank is reported to settle
// such an invoice in hryvnias. That was said in monobank's developer chat (noted
// 2026-12-17), and the specs do not say it. See Amount and Currency of
// [Client.InvoiceStatus], and ask the bank before the first such refund.
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
//
// What each outcome means:
//   - [ErrNilRequest], [ErrEmptyID] (an empty or blank
//     InvoiceID) or
//     [ErrInvalidAmount] (Amount zero or negative): nothing was sent.
//   - any other result: as for [Client.CancelInvoice], including what
//     to do after a timeout, a 408 or a 5xx.
//
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--cancel
func (c *Client) CancelInvoicePartial(ctx context.Context, in *PartialCancelRequest) (*CancelResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if blankID(in.InvoiceID) {
		return nil, emptyID("InvoiceID")
	}
	if in.Amount <= 0 {
		return nil, fmt.Errorf("%w: PartialCancelRequest.Amount must be positive", ErrInvalidAmount)
	}
	return moveMoney(ctx, c, "/api/merchant/invoice/cancel", in, new(CancelResponse), in.InvoiceID)
}

// FinalizeInvoicePartial captures part of a hold: exactly in.Amount, in
// minor units, and the bank releases the rest of the authorized funds.
// Unlike [Client.FinalizeInvoice], it never leaves the amount off the
// wire: a zero or negative Amount returns [ErrInvalidAmount] and
// nothing is sent. Give Items for fiscalization when the captured
// amount differs from the original payment.
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
//
// What each outcome means:
//   - [ErrNilRequest], [ErrEmptyID] (an empty or blank
//     InvoiceID) or
//     [ErrInvalidAmount] (Amount zero or negative): nothing was sent.
//   - any other result: as for [Client.FinalizeInvoice], including
//     what to do after a timeout, a 408 or a 5xx.
//
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--finalize
func (c *Client) FinalizeInvoicePartial(ctx context.Context, in *PartialFinalizeRequest) (*FinalizeResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if blankID(in.InvoiceID) {
		return nil, emptyID("InvoiceID")
	}
	if in.Amount <= 0 {
		return nil, fmt.Errorf("%w: PartialFinalizeRequest.Amount must be positive", ErrInvalidAmount)
	}
	return moveMoney(ctx, c, "/api/merchant/invoice/finalize", in, new(FinalizeResponse), in.InvoiceID)
}

// checkInvoiceAmount returns [ErrInvalidAmount] for a negative amount,
// which this SDK never sends, and for the two combinations the bank
// refuses on invoice/create: zero for debit, hold and the empty type
// (the API default is debit), and a non-zero amount for verification.
// A type it does not list is only checked for a negative amount: the
// bank may add types, and refusing a value this SDK has not heard of
// would block them. It is the check of [Client.CreateInvoice], so its
// texts name that request's field.
func checkInvoiceAmount(t PaymentType, amount int64) error {
	switch t {
	case "", PaymentDebit, PaymentHold:
		if amount <= 0 {
			return fmt.Errorf("%w: CreateInvoiceRequest.Amount must be positive unless PaymentType is verification",
				ErrInvalidAmount)
		}
	case PaymentVerification:
		if amount != 0 {
			return fmt.Errorf("%w: CreateInvoiceRequest.Amount must be 0 for a verification invoice", ErrInvalidAmount)
		}
	default:
		if amount < 0 {
			return fmt.Errorf("%w: CreateInvoiceRequest.Amount must not be negative", ErrInvalidAmount)
		}
	}

	return nil
}

// checkDirectPaymentType returns [ErrInvalidPaymentType] for
// [PaymentVerification], the one type the SDK knows that payment-direct
// and wallet/payment do not take. It runs before the amount check: for
// a verification request the amount may be fine, and [ErrInvalidAmount]
// would point at the wrong field. Other values are left to the bank, as
// in [checkInvoiceAmount].
func checkDirectPaymentType(t PaymentType) error {
	if t == PaymentVerification {
		return fmt.Errorf("%w: PaymentType must be %s or %s here, a verification is for CreateInvoice only",
			ErrInvalidPaymentType, PaymentDebit, PaymentHold)
	}

	return nil
}

// requirePositiveAmount returns [ErrInvalidAmount] for an amount of zero
// or less, so that a bug which computes such an amount stops before the
// request is sent. field is the path of the amount in the request, as the
// caller writes it; the text names it and never the amount.
func requirePositiveAmount(field string, amount int64) error {
	if amount <= 0 {
		return fmt.Errorf("%w: %s must be positive", ErrInvalidAmount, field)
	}

	return nil
}

// moveMoney sends in as the JSON body of a POST to path, for the invoice
// invoiceID, and reads the answer into out. Both callers move money, so it
// is sent once.
func moveMoney[T any](ctx context.Context, c *Client, path string, in any, out *T, invoiceID string) (*T, error) {
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, out, askedFor{field: fieldInvoiceID, id: invoiceID}, fieldStatus)
}

// RemoveInvoice invalidates an unpaid invoice. After that the
// checkout page stops working. To cancel an ALREADY paid invoice
// use [Client.CancelInvoice] (refund).
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// if the bank invalidated the invoice and only the answer was lost, a
// repeat could report that as a failure. After a timeout, a 408 or a 5xx
// read [Client.InvoiceStatus]; the docs name no status for an
// invalidated invoice.
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--remove
//
// An empty or blank invoiceID returns [ErrEmptyID] before the request.
func (c *Client) RemoveInvoice(ctx context.Context, invoiceID string) error {
	if blankID(invoiceID) {
		return emptyID("invoiceID")
	}
	body, err := reqtext.Marshal(RemoveRequest{InvoiceID: invoiceID}, "acquiring", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/invoice/remove", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.sendWrite(req, askedFor{field: fieldInvoiceID, id: invoiceID})
}

// FiscalChecks returns the fiscal checks attached to an invoice
// (fiscalized via Checkbox, monopay or Vchasno.Kasa — see
// [FiscalizationSource]). One invoice may have multiple checks: a
// sale and a return. For an invoice of a terminal with payment
// splitting the spec says the list holds the checks of every split
// receiver with a cash register connected, in creation order, possibly
// from different providers; [FiscalCheck.SplitReceiverID] names the
// receiver of each check.
//
// The docs do not say what comes for an invoice without checks. An answer
// without the list is an error, and null or [] is an empty list.
// https://monobank.ua/api-docs/acquiring/extras/prro/get--api--merchant--invoice--fiscal-checks
//
// A slog JSON handler writes this slice as wire JSON. To keep the
// mask, log individual elements or just the count.
//
// An empty or blank invoiceID returns [ErrEmptyID] before the request.
func (c *Client) FiscalChecks(ctx context.Context, invoiceID string) ([]FiscalCheck, error) {
	if blankID(invoiceID) {
		return nil, emptyID("invoiceID")
	}
	q := url.Values{}
	q.Set("invoiceId", invoiceID)
	uri := "/api/merchant/invoice/fiscal-checks"
	if s := q.Encode(); s != "" {
		uri += "?" + s
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	// A row may have the ID too, which [FiscalCheck] does not.
	type checkRow struct {
		FiscalCheck

		InvoiceID json.RawMessage `json:"invoiceId"`
	}
	checks := func(rows []checkRow) []FiscalCheck {
		if rows == nil {
			return nil
		}
		out := make([]FiscalCheck, len(rows))
		for i, row := range rows {
			out[i] = row.FiscalCheck
		}

		return out
	}
	rows, err := readList(c, req, askedFor{field: fieldInvoiceID, id: invoiceID, rows: "checks"}, "checks", true,
		func(rows []checkRow) *FiscalChecksResponse { return &FiscalChecksResponse{Checks: checks(rows)} })

	return checks(rows), err
}

// leavesOpen reports whether err of a request leaves open what the bank did.
// The root client says it only of requests that change something by their
// method.
func leavesOpen(err error) bool {
	var answer *monobank.APIError
	if errors.As(err, &answer) {
		s := answer.StatusCode

		return s < 400 || s == http.StatusRequestTimeout || s >= 500
	}

	return !monobank.NotSent(err)
}

// Receipt returns the base64-encoded PDF receipt for an invoice. If
// email is non-empty, the bank also sends a copy by email. The docs
// note that this method does not work with a test token, and a client
// in [ModeTest] refuses the call; see [ErrTestMode].
//
// With an email the request is sent once, without the client's automatic
// retries: it is a GET, but it makes the bank send a letter, and a retry
// after a 5xx the bank had already acted on would send the customer a
// second one. An [*monobank.APIError] with a 4xx status other than 408 means
// that no letter was sent, and so does [monobank.NotSent]. After any other
// failure of the request, a timeout, a 408 or a 5xx included, the letter may
// have been sent, and the error says so; call again without
// email to get the PDF, and repeat the email only if a second letter is
// acceptable. The letter request is sent once only through the SDK's client
// and transport; a RoundTripper of yours that replaces the body or sets
// GetBody, or a retry layer of your own (a retrying round tripper,
// [monobank.WithHTTPDoer]), can send it again. Without an email the call is
// retried as usual.
// https://monobank.ua/api-docs/acquiring/methods/ia/get--api--merchant--invoice--receipt
//
// A 200 without a file is an error if no email was given. With an email it
// is not: the docs do not say that the file then comes too.
//
// An empty or blank invoiceID returns [ErrEmptyID] before the request, and
// an email of whitespace only [ErrInvalidRequest].
func (c *Client) Receipt(ctx context.Context, invoiceID, email string) (*ReceiptResponse, error) {
	if err := c.guardReceipt(); err != nil {
		return nil, err
	}
	if blankID(invoiceID) {
		return nil, emptyID("invoiceID")
	}
	if email != "" && strings.TrimSpace(email) == "" {
		return nil, invalid("email has only whitespace; pass an empty one for no letter")
	}
	q := url.Values{}
	q.Set("invoiceId", invoiceID)
	if email != "" {
		q.Set("email", email)
	}
	reqCtx := ctx
	if email != "" {
		reqCtx = noretry.With(ctx)
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet,
		"/api/merchant/invoice/receipt?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	// Also in send, but there it would get the note.
	if err := reqtext.URL(req.URL, "acquiring", ErrInvalidRequest); err != nil {
		return nil, err
	}
	const mayBeSent = "the letter may have been sent"
	a, err := c.send(req)
	if err != nil {
		if email != "" && leavesOpen(err) {
			err = withNote(err, mayBeSent)
		}

		return nil, err
	}
	o, err := parseAnswer[ReceiptResponse](a.body, a.cut)
	var out ReceiptResponse
	if err == nil {
		err = askedFor{field: fieldInvoiceID, id: invoiceID}.check(a.body, o)
	}
	if err == nil {
		var bad map[string]error
		out, bad = decode[ReceiptResponse](o)
		// The spec does not require the file. With an email the letter is
		// what was asked for; without one, only the file is.
		if email == "" {
			err = o.need(bad, "file")
		}
	}
	report(a, &out, err)
	if email != "" {
		err = withNote(err, mayBeSent)
	}
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// PaymentDirect charges a card by its raw details (raw PAN/exp/CVV).
// CAUTION: requires PCI DSS certification — your environment must
// be allowed to handle card data. If not, use [Client.CreateInvoice]
// (where Mono collects the card data for you). A client in [ModeTest]
// refuses a basket with split lines; see [ErrTestMode]. A zero or
// negative Amount returns [ErrInvalidAmount] and nothing is sent.
// PaymentType [PaymentVerification] returns [ErrInvalidPaymentType], also
// without sending: the spec accepts debit and hold only.
//
// The limits that the spec states are checked after those three errors, and
// the first fault gives the error, in this order: [ErrDestinationTooLong],
// [ErrCommentTooLong], [ErrTooManyMetadata], [ErrInvalidDiscount], as for
// [Client.CreateInvoice], and then [ErrEmptyRedirectURL], for
// InitiationKind [InitClient] without a RedirectURL. Last comes
// [ErrInvalidRequest], for a Currency that is neither 0 nor 1 to 999, and for a
// CardData whose number, expiry or CVV has not the form of one. The error names
// the field and not its value.
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--payment-direct
//
// Check the response Status before TDSUrl; see [PaymentDirectResponse].
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
// After a lost response do not charge again; see "Unknown outcomes" in the
// package documentation.
func (c *Client) PaymentDirect(ctx context.Context, in *PaymentDirectRequest) (*PaymentDirectResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := checkDirectPaymentType(in.PaymentType); err != nil {
		return nil, err
	}
	if err := c.guardSplitLines("PaymentDirect", in.MerchantPaymInfo); err != nil {
		return nil, err
	}
	if err := requirePositiveAmount("PaymentDirectRequest.Amount", in.Amount); err != nil {
		return nil, err
	}
	if err := checkOrderData(in.MerchantPaymInfo); err != nil {
		return nil, err
	}
	if err := checkRedirectURL(in.InitiationKind, in.RedirectURL); err != nil {
		return nil, err
	}
	if err := checkRequestCurrency("PaymentDirectRequest", in.Currency); err != nil {
		return nil, err
	}
	if err := checkCardData(in.CardData); err != nil {
		return nil, err
	}
	body, err := marshalOrder(in, in.MerchantPaymInfo)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(errcode.Data(noretry.With(ctx)), http.MethodPost,
		"/api/merchant/invoice/payment-direct", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, new(PaymentDirectResponse), askedFor{}, fieldInvoiceID, fieldStatus)
}

// SyncPayment is a synchronous charge for Apple Pay/Google Pay and
// tokenized PAN flows. Requires extended merchant scope (PCI DSS).
// Unlike [Client.PaymentDirect] (raw PAN+CVV), the Apple Pay / Google
// Pay payloads here carry data already extracted from the wallet's
// crypto-container (DPAN token, ECI, cryptogram) — see
// [ApplePayPayload]. The current Apple Pay and Google Pay guides send
// the raw encrypted token through [Client.WalletPayment] instead
// (AToken / GToken).
//
// MerchantPaymInfo is a [SyncMerchantPaymInfo], with only Reference and
// Destination: that is all the spec gives merchantPaymInfo here, and with
// no basket the split guard of [ErrTestMode] has nothing to check. A zero
// or negative Amount returns [ErrInvalidAmount] and nothing is sent. So do,
// with [ErrInvalidRequest], a request without a Currency, one with none
// or several of CardData, ApplePay and GooglePay, since the spec asks for one,
// and one whose number, expiry or CVV has not the form of one. The error names
// the field and not its value.
//
// Set the X-Cms / X-Cms-Version headers with [WithCMS] if you build a
// payment module for a CMS: the spec lists them on this operation too.
//
// The older ReDoc spec describes this endpoint. monobank.ua/api-docs has
// no page of its own for it: the payment-direct page carries it only in
// its hidden machine-readable text, with the same two merchantPaymInfo
// fields, so a person reading that page will not see it.
// https://api.monobank.ua/docs/acquiring.html#tag/Vyklyki-dlya-mercha-z-rozshyrenym-dostupom/paths/~1api~1merchant~1invoice~1sync-payment/post
//
// The request has no webHookUrl, so do not wait for a webhook. Read Status
// in the response: only [InvoiceSuccess] is a payment. While it is not
// final, follow the InvoiceID with [Client.PollInvoice], which stops at
// [InvoiceHold] only with [PollOptions].TreatHoldAsTerminal.
//
// An entry of CancelList that cannot be used gives an error next to the result,
// as in [Client.InvoiceStatus]. The payment may have been made then: read the
// InvoiceID and the Status before you pay or refund again.
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
// After a lost response do not charge again; see "Unknown outcomes" in the
// package documentation.
func (c *Client) SyncPayment(ctx context.Context, in *SyncPaymentRequest) (*SyncPaymentResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := requirePositiveAmount("SyncPaymentRequest.Amount", in.Amount); err != nil {
		return nil, err
	}
	if err := checkSyncPayment(in); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(errcode.Data(noretry.With(ctx)), http.MethodPost,
		"/api/merchant/invoice/sync-payment", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, new(SyncPaymentResponse), askedFor{}, fieldInvoiceID, fieldStatus)
}
