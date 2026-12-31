package acquiring

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// SubscriptionStatus is the state of a recurring payment.
type SubscriptionStatus string

// Possible SubscriptionStatus values.
const (
	SubscriptionActive    SubscriptionStatus = "active"
	SubscriptionCancelled SubscriptionStatus = "cancelled"
)

// SubscriptionAction is an operation on a recurring payment. At the
// time of writing, the API supports only "cancel".
type SubscriptionAction string

// Possible SubscriptionAction values.
const (
	SubscriptionCancel SubscriptionAction = "cancel"
)

// SubscriptionPaymentStatus is the status of a single subscription
// charge.
type SubscriptionPaymentStatus string

// Possible SubscriptionPaymentStatus values.
const (
	SubscriptionPaymentNew     SubscriptionPaymentStatus = "new"
	SubscriptionPaymentSuccess SubscriptionPaymentStatus = "success"
	SubscriptionPaymentFailed  SubscriptionPaymentStatus = "failed"
)

// SubscriptionWebHookURLs is a pair of callbacks for subscription
// events.
//
//	ChargeUrl is notified about each charge, successful or failed.
//	StatusUrl is notified about the subscription's status.
//
// Mono documents neither the body schema nor a signature (x-sign) for
// these callbacks, so the SDK ships no type for them and cannot
// authenticate them. Treat a callback only as a trigger to read the
// current state with [Client.SubscriptionStatus] and
// [Client.SubscriptionPayments].
type SubscriptionWebHookURLs struct {
	ChargeURL string `json:"chargeUrl,omitempty"`
	StatusURL string `json:"statusUrl,omitempty"`
}

// SubscriptionCreateRequest is the body of
// POST /api/merchant/subscription/create.
//
// Interval is a string in the form "{N}{unit}" where unit is one
// of d (day), w (week), m (month), y (year). Mono's documented
// examples are exactly:
//
//	"1d"  — daily
//	"2w"  — every two weeks
//	"1m"  — monthly
//	"1y"  — yearly
//
// The docs give only these examples and no further rules. Another form, and
// an N of 0, which names no interval, returns [ErrInvalidRequest] before
// the request; how large N may be is left to the bank.
type SubscriptionCreateRequest struct {
	Amount      int64                    `json:"amount"`
	Currency    currency.Code            `json:"ccy,omitempty"`
	RedirectURL string                   `json:"redirectUrl,omitempty"`
	WebHookURLs *SubscriptionWebHookURLs `json:"webHookUrls,omitempty"`
	Interval    string                   `json:"interval"`
	// Validity is in seconds. The spec words it as for an invoice: the
	// default is 24 hours and the maximum is 30 days, and a longer value
	// is cut to 30 days.
	Validity int64 `json:"validity,omitempty"`
}

// SubscriptionCreateResponse is the response of /subscription/create.
type SubscriptionCreateResponse struct {
	SubscriptionID string `json:"subscriptionId"`
	PageURL        string `json:"pageUrl"`
}

// SubscriptionEditRequest is the body of
// POST /api/merchant/subscription/edit. RefundAmount, when set, refunds
// that amount along with the cancellation; when omitted, nothing is
// refunded and only the cancel is performed.
type SubscriptionEditRequest struct {
	SubscriptionID string             `json:"subscriptionId"`
	Action         SubscriptionAction `json:"action"`
	RefundAmount   int64              `json:"refundAmount,omitempty"`
}

// SubscriptionRemoveRequest is the body of
// POST /api/merchant/subscription/remove.
type SubscriptionRemoveRequest struct {
	SubscriptionID string `json:"subscriptionId"`
}

// SubscriptionSummary is the success/failure counter over the
// lifetime of a subscription.
type SubscriptionSummary struct {
	TotalPaid   int `json:"totalPaid"`
	TotalFailed int `json:"totalFailed"`
}

// SubscriptionWalletData is the tokenized card a subscription is
// bound to.
type SubscriptionWalletData struct {
	CardToken          string       `json:"cardToken"`
	WalletID           string       `json:"walletId"`
	Status             WalletStatus `json:"status"`
	FailureDescription string       `json:"failureDescription,omitempty"`
}

// SubscriptionStatusResponse is the response of
// GET /api/merchant/subscription/status.
//
// The API exposes no "paid until" date. NextChargeDate is documented
// only as the date of the next charge; read right after a successful
// charge, it marks where the period just paid for ends. Store it at
// that point: after a failed charge or a cancellation it no longer
// tells you that.
type SubscriptionStatusResponse struct {
	SubscriptionID string             `json:"subscriptionId"`
	Status         SubscriptionStatus `json:"status"`
	// StartDate is the date of the first charge.
	StartDate string `json:"startDate"`
	// EndDate is described inconsistently: the status endpoint calls
	// it the date the subscription was cancelled, the list endpoint
	// "the end date of the subscription", and both samples set it on an
	// active subscription. Do not use it for access control.
	EndDate  string        `json:"endDate,omitempty"`
	Amount   int64         `json:"amount"`
	Currency currency.Code `json:"ccy"`
	Interval string        `json:"interval"`
	// NextChargeDate is the date of the next scheduled charge.
	NextChargeDate   string                 `json:"nextChargeDate,omitempty"`
	CancellationDesc string                 `json:"cancellationDesc,omitempty"`
	Summary          SubscriptionSummary    `json:"summary"`
	WalletData       SubscriptionWalletData `json:"walletData"`
}

// AmountMoney returns Amount as a typed [money.Money] with Currency
// attached — consistent with the money.Money used elsewhere in the
// SDK, since the wire ships subscription amounts as a bare minor-unit
// int64 alongside a separate ccy.
func (s SubscriptionStatusResponse) AmountMoney() money.Money {
	return money.New(s.Amount, s.Currency)
}

// Pagination is the standard page wrapper for subscription and
// payment lists.
type Pagination struct {
	TotalItems   int `json:"totalItems"`
	ItemsPerPage int `json:"itemsPerPage"`
	CurrentPage  int `json:"currentPage"`
	TotalPages   int `json:"totalPages"`
}

// SubscriptionPayment is a single subscription charge (an element
// of /payments).
//
// The API returns no per-charge identifier. Use (subscription ID,
// ChargedAt) as the idempotency key, and update Status under that key:
// a charge reported as "new" may later become "success" or "failed".
type SubscriptionPayment struct {
	Amount    int64                     `json:"amount"`
	Currency  currency.Code             `json:"ccy"`
	Status    SubscriptionPaymentStatus `json:"status"`
	ChargedAt string                    `json:"chargedAt"`
}

// AmountMoney returns Amount as a typed [money.Money] with Currency
// attached.
func (p SubscriptionPayment) AmountMoney() money.Money {
	return money.New(p.Amount, p.Currency)
}

// SubscriptionPaymentsResponse is the response of
// GET /api/merchant/subscription/payments.
type SubscriptionPaymentsResponse struct {
	Payments   []SubscriptionPayment `json:"payments"`
	Pagination Pagination            `json:"pagination"`
}

// SubscriptionListItem is a single entry in a subscription list.
// Dates are RFC 3339 date-times.
type SubscriptionListItem struct {
	SubscriptionID string `json:"subscriptionId"`
	Amount         int64  `json:"amount"`
	Interval       string `json:"interval"`
	// StartDate is documented here as the subscription's start date
	// (on the status endpoint: the date of the first charge).
	StartDate string `json:"startDate"`
	// Created is when the subscription was created.
	Created string `json:"created"`
	// NextChargeDate is the next charge date.
	NextChargeDate string `json:"nextChargeDate,omitempty"`
	// EndDate: see [SubscriptionStatusResponse.EndDate].
	EndDate string             `json:"endDate,omitempty"`
	Status  SubscriptionStatus `json:"status"`
}

// AmountMoney returns Amount as a typed [money.Money]. The list
// endpoint does not ship a per-row currency, so Code is left unset
// (zero); the amount's Minor value is still exact. Fetch the
// subscription's status for the currency-qualified amount.
func (i SubscriptionListItem) AmountMoney() money.Money {
	return money.New(i.Amount, 0)
}

// SubscriptionsListResponse is the response of
// GET /api/merchant/subscription/list.
type SubscriptionsListResponse struct {
	List       []SubscriptionListItem `json:"list,omitempty"`
	Pagination Pagination             `json:"pagination"`
}

// SubscriptionListOptions holds filters / pagination for
// [Client.SubscriptionList]. DateFrom is required (pass a non-zero
// time, otherwise the API returns 400).
type SubscriptionListOptions struct {
	Status   SubscriptionStatus
	Limit    int
	Page     int
	DateFrom time.Time
	DateTo   time.Time
}

// SubscriptionPaymentsOptions holds filters / pagination for
// [Client.SubscriptionPayments]. SubscriptionID and DateFrom are
// required.
type SubscriptionPaymentsOptions struct {
	SubscriptionID string
	Limit          int
	Page           int
	DateFrom       time.Time
	DateTo         time.Time
}

// SubscriptionCreate creates a recurring payment. The user must pay
// the first charge on PageURL; afterwards Mono charges Amount every
// Interval (for example "1m") against the tokenized card on its own.
// WebHookURLs.ChargeURL/StatusURL are notified about events; see
// [SubscriptionWebHookURLs] for how to handle them. A zero or negative
// Amount returns [ErrInvalidAmount], a Currency that is neither 0 nor 1 to
// 999, or a negative Validity, [ErrInvalidRequest], and nothing is sent.
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
// After a lost response, a missing list entry does not rule out an
// active subscription. Confirm the outcome before creating another.
//
// An answer with an errCode, an errorCode or an errorDescription is an error.
// If it has the subscriptionId or the pageUrl too, the result comes with the
// error: something may have been created.
func (c *Client) SubscriptionCreate(ctx context.Context, in *SubscriptionCreateRequest) (*SubscriptionCreateResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := requirePositiveAmount("SubscriptionCreateRequest.Amount", in.Amount); err != nil {
		return nil, err
	}
	if err := checkCurrencyAndValidity("SubscriptionCreateRequest", in.Currency, in.Validity); err != nil {
		return nil, err
	}
	if err := checkInterval(in.Interval); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/subscription/create", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, new(SubscriptionCreateResponse), askedFor{}, fieldSubscriptionID, fieldPageURL)
}

// SubscriptionEdit manages an existing subscription. The only
// action currently supported is [SubscriptionCancel], which stops
// further charges. Already completed charges stay paid unless
// RefundAmount > 0 is passed, in which case that amount is refunded
// along with the cancellation. A zero RefundAmount stays off the wire,
// which the docs define as no refund; a negative one returns
// [ErrInvalidAmount] and nothing is sent.
//
// The request is sent once, also with [monobank.WithUnsafeRetries],
// with or without a refund: a repeat could refund twice, or report a
// cancellation that worked as a failure.
//
// With RefundAmount > 0, the outcome is unknown after a lost response.
// Do not resend automatically; check the subscription first
// ([Client.SubscriptionStatus]). It shows whether the subscription is
// cancelled, but has no field for the refund, so a cancelled status does
// not prove that the refund was made. Do not refund again until the bank
// confirms the outcome.
//
// An empty or blank SubscriptionID returns [ErrEmptyID], an Action other
// than cancel [ErrInvalidRequest], and nothing is sent.
func (c *Client) SubscriptionEdit(ctx context.Context, in *SubscriptionEditRequest) error {
	if in == nil {
		return ErrNilRequest
	}
	if blankID(in.SubscriptionID) {
		return emptyID("SubscriptionID")
	}
	if in.RefundAmount < 0 {
		return fmt.Errorf("%w: SubscriptionEditRequest.RefundAmount must not be negative", ErrInvalidAmount)
	}
	if in.Action != SubscriptionCancel {
		return invalid("SubscriptionEditRequest.Action must be cancel")
	}
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/subscription/edit", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.sendWrite(req, askedFor{field: fieldSubscriptionID, id: in.SubscriptionID})
}

// SubscriptionRemove invalidates a subscription that has not been
// charged yet (for example, one whose first payment was never made).
// To stop a subscription that already has charges, use
// [Client.SubscriptionEdit] with [SubscriptionCancel], optionally with
// RefundAmount.
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// if the bank removed the subscription and only the answer was lost, a
// repeat could report that as a failure.
//
// An empty or blank subscriptionID returns [ErrEmptyID] before the request.
func (c *Client) SubscriptionRemove(ctx context.Context, subscriptionID string) error {
	if blankID(subscriptionID) {
		return emptyID("subscriptionID")
	}
	body, err := reqtext.Marshal(SubscriptionRemoveRequest{SubscriptionID: subscriptionID}, "acquiring", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/subscription/remove", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.sendWrite(req, askedFor{field: fieldSubscriptionID, id: subscriptionID})
}

// SubscriptionStatus returns the subscription's current state:
// dates, charge counters, the bound card. Use for reconciliation
// against your own DB.
//
// An empty or blank subscriptionID returns [ErrEmptyID] before the request.
func (c *Client) SubscriptionStatus(ctx context.Context, subscriptionID string) (*SubscriptionStatusResponse, error) {
	if blankID(subscriptionID) {
		return nil, emptyID("subscriptionID")
	}
	q := url.Values{}
	q.Set("subscriptionId", subscriptionID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/subscription/status?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readObject(c, req, new(SubscriptionStatusResponse), askedFor{field: fieldSubscriptionID, id: subscriptionID},
		fieldSubscriptionID, fieldStatus, fieldAmount, fieldCurrency)
}

// SubscriptionList returns a page of the merchant's subscriptions
// for the given period. opts.DateFrom is required. Limit/Page drive
// pagination (API defaults: limit=20, page=1); zero leaves it to the
// default. A DateTo before DateFrom returns [ErrInvalidPeriod] and a
// negative Limit or Page [ErrInvalidRequest], before the request.
//
// A row whose ID, status or amount cannot be read is left out and named in
// the error, which comes together with the rest of the page.
func (c *Client) SubscriptionList(ctx context.Context, opts SubscriptionListOptions) (*SubscriptionsListResponse, error) {
	out, _, _, err := c.subscriptionList(ctx, opts)

	return out, err
}

func (c *Client) subscriptionList(ctx context.Context, opts SubscriptionListOptions) (*SubscriptionsListResponse, []json.RawMessage, pageNumber, error) {
	if opts.DateFrom.IsZero() {
		return nil, nil, pageNumber{}, fmt.Errorf("SubscriptionList: DateFrom is required")
	}
	if err := checkPage(opts.DateFrom, opts.DateTo, opts.Limit, opts.Page); err != nil {
		return nil, nil, pageNumber{}, err
	}
	q := url.Values{}
	// The docs ask for RFC 3339 and their example carries an offset
	// (2024-06-26T18:12:44+03:00). Sending UTC is the same instant in
	// the same format; normalise so the query does not depend on the
	// caller's location.
	q.Set("dateFrom", opts.DateFrom.UTC().Format(time.RFC3339))
	if !opts.DateTo.IsZero() {
		q.Set("dateTo", opts.DateTo.UTC().Format(time.RFC3339))
	}
	if opts.Status != "" {
		q.Set("status", string(opts.Status))
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Page > 0 {
		q.Set("page", strconv.Itoa(opts.Page))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/subscription/list?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, nil, pageNumber{}, fmt.Errorf("create request: %w", err)
	}

	var place pageNumber
	var raw []json.RawMessage // the rows
	out, err := fetch(c, req, askedFor{}, func(o object) (*SubscriptionsListResponse, error) {
		var err error
		raw, err = o.list(fieldList, true)
		if err != nil {
			return nil, err
		}
		read, err := readRows(fieldList, fieldSubscriptionID, askedFor{}, raw, readSubscriptionListItem)
		// The rows are in read, and the rest of the page is not money.
		o.drop(fieldList)
		place = o.pageNumber()
		out, _ := decode[SubscriptionsListResponse](o)
		out.List = read

		return &out, err
	}, fieldList)

	return out, raw, place, err
}

// SubscriptionPayments returns a page of charges for a specific
// subscription. opts.SubscriptionID and opts.DateFrom are required. An
// empty or blank SubscriptionID returns [ErrEmptyID] before the request. The
// period and the page are checked as in [Client.SubscriptionList].
//
// A missing charge in this list does not establish that the buyer was
// never charged. Reconcile before initiating another payment. If the list
// is empty, first try an earlier DateFrom, then look at Summary.TotalPaid
// from [Client.SubscriptionStatus] before taking access away; see
// [ClassifyChargeWithPaid].
//
// The docs do not state the order of the charges, and a page holds 20 by
// default. To find the latest one, read every page with
// [Client.SubscriptionPaymentsAll] and compare ChargedAt.
//
// A charge whose status, amount or currency cannot be read is left out, and
// a [monobank.RowError] comes together with the rest of the page.
func (c *Client) SubscriptionPayments(ctx context.Context, opts SubscriptionPaymentsOptions) (*SubscriptionPaymentsResponse, error) {
	out, _, _, err := c.subscriptionPayments(ctx, opts)

	return out, err
}

func (c *Client) subscriptionPayments(ctx context.Context, opts SubscriptionPaymentsOptions) (*SubscriptionPaymentsResponse, []json.RawMessage, pageNumber, error) {
	if blankID(opts.SubscriptionID) {
		return nil, nil, pageNumber{}, fmt.Errorf("%w: SubscriptionPayments: SubscriptionID is required", ErrEmptyID)
	}
	if opts.DateFrom.IsZero() {
		return nil, nil, pageNumber{}, fmt.Errorf("SubscriptionPayments: DateFrom is required")
	}
	if err := checkPage(opts.DateFrom, opts.DateTo, opts.Limit, opts.Page); err != nil {
		return nil, nil, pageNumber{}, err
	}
	q := url.Values{}
	q.Set("subscriptionId", opts.SubscriptionID)
	// Same UTC normalisation as SubscriptionList.
	q.Set("dateFrom", opts.DateFrom.UTC().Format(time.RFC3339))
	if !opts.DateTo.IsZero() {
		q.Set("dateTo", opts.DateTo.UTC().Format(time.RFC3339))
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Page > 0 {
		q.Set("page", strconv.Itoa(opts.Page))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/subscription/payments?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, nil, pageNumber{}, fmt.Errorf("create request: %w", err)
	}

	var place pageNumber
	var raw []json.RawMessage // the rows
	asked := askedFor{field: fieldSubscriptionID, id: opts.SubscriptionID, rows: "payments"}
	out, err := fetch(c, req, asked, func(o object) (*SubscriptionPaymentsResponse, error) {
		var err error
		raw, err = o.list("payments", true)
		if err != nil {
			return nil, err
		}
		read, err := readRows("payments", fieldSubscriptionID, asked, raw, readSubscriptionPayment)
		// The rows are in read, and the rest of the page is not money.
		o.drop("payments")
		place = o.pageNumber()
		out, _ := decode[SubscriptionPaymentsResponse](o)
		out.Payments = read

		return &out, err
	}, "payments")

	return out, raw, place, err
}

// SubscriptionListAll lazily iterates every page of
// [Client.SubscriptionList]. Useful for a full pass without
// managing Page by hand.
//
// Do not change subscriptions inside the loop. The bank gives the list by page
// number, so one that leaves the list, such as a cancelled one with Status
// [SubscriptionActive], moves the rest up: some of them are never seen, and
// nothing reports it. Collect them first, then change them:
//
//	opts := acquiring.SubscriptionListOptions{Status: acquiring.SubscriptionActive, DateFrom: from, Limit: 50}
//	var ids []string
//	for s, err := range cli.SubscriptionListAll(ctx, opts) {
//	    if err != nil { return err }
//	    ids = append(ids, s.SubscriptionID)
//	}
//	for _, id := range ids {
//	    err := cli.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{
//	        SubscriptionID: id, Action: acquiring.SubscriptionCancel,
//	    })
//	    if err != nil { return err }
//	}
//
// A row that cannot be read gives a [monobank.RowError] after the readable rows
// of its page, and a caller that does not stop at it gets the rest of the list.
// Any other error is the last item. That includes a page with rows if no page said
// what TotalPages is, since there may be more rows. An empty page before the
// last one does not end the walk, but three of them in a row do, with an
// error that matches [monobank.ErrEmptyResponse].
//
// The walk also ends with such an error when the bank does not give the page
// asked for: its CurrentPage is another one, or, in answers without it, the
// same page comes three times in a row while TotalPages says there are more.
// The rows of that answer are not given. A bank that counts from 0 is
// recognised by the first CurrentPage it gives. A page past the end, asked for
// because the list shrank or by opts.Page, may be answered with the last page:
// that ends the walk without an error, and so does a page with a TotalPages
// below the page asked for and without a new row. In answers without a
// CurrentPage a new row there is one that the walk has not given and that is not
// on the page before. Rows with such a TotalPages and with the
// number of the page asked for contradict each other, also in the first answer
// of a walk that opts.Page starts past the end: that is an error as above, since
// there may be more, and the rows are not given.
//
// A subscription that an earlier page has given, because the list moved
// between two requests, is not given again. Ten pages in a row without a new
// one, while TotalPages says there are more, end the walk with an error as
// above.
func (c *Client) SubscriptionListAll(ctx context.Context, opts SubscriptionListOptions) iter.Seq2[SubscriptionListItem, error] {
	return func(yield func(SubscriptionListItem, error) bool) {
		id := func(s SubscriptionListItem) string { return s.SubscriptionID }
		walkPages(ctx, opts.Page, id, yield, func(page int) (*rowsPage[SubscriptionListItem], error) {
			cur := opts
			cur.Page = page
			resp, raw, place, err := c.subscriptionList(ctx, cur)
			if resp == nil {
				return nil, err
			}

			return &rowsPage[SubscriptionListItem]{resp.List, raw, place}, err
		})
	}
}

// SubscriptionPaymentsAll lazily iterates every page of
// [Client.SubscriptionPayments] for a specific subscription. Errors come as
// in [Client.SubscriptionListAll].
//
// A charge that an earlier page has given, because a new one moved it to the
// next page while the walk runs, is not given again. The API gives a charge
// no id, so it is told by the moment of ChargedAt with the status, the amount
// and the currency. Two charges alike in all of these on different pages are
// given once. One whose status changed in between comes again with the new
// status. A charge without a readable ChargedAt is never taken for another one.
func (c *Client) SubscriptionPaymentsAll(ctx context.Context, opts SubscriptionPaymentsOptions) iter.Seq2[SubscriptionPayment, error] {
	return func(yield func(SubscriptionPayment, error) bool) {
		walkPages(ctx, opts.Page, chargeKey, yield, func(page int) (*rowsPage[SubscriptionPayment], error) {
			cur := opts
			cur.Page = page
			resp, raw, place, err := c.subscriptionPayments(ctx, cur)
			if resp == nil {
				return nil, err
			}

			return &rowsPage[SubscriptionPayment]{resp.Payments, raw, place}, err
		})
	}
}

// chargeKey tells a charge from the others of its subscription, "" if it has
// no readable date: charges alike may then be two.
func chargeKey(p SubscriptionPayment) string {
	at, ok := readDate(p.ChargedAt)
	if !ok {
		return ""
	}

	return fmt.Sprintf("%s %s %d %d", at.UTC().Format(time.RFC3339Nano), p.Status, p.Amount, p.Currency)
}
