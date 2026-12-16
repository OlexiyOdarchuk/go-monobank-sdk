package acquiring

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// ErrNilRequest is returned from mutating endpoints when a nil body
// is passed.
var ErrNilRequest = errors.New("request body is nil")

// ErrInvalidAmount is returned by [Client.CancelInvoice] and
// [Client.FinalizeInvoice], before any request is sent, when Amount is
// negative. Nothing was refunded or captured.
var ErrInvalidAmount = errors.New("acquiring: amount must not be negative")

// CreateInvoice creates a new invoice and returns its id and the URL
// to show the client (Mono's checkout page). PaymentType selects the
// scenario: PaymentDebit captures immediately, PaymentHold
// authorizes followed by [Client.FinalizeInvoice].
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--create
func (c *Client) CreateInvoice(ctx context.Context, in *CreateInvoiceRequest) (*CreateInvoiceResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/api/merchant/invoice/create", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out CreateInvoiceResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// InvoiceStatus returns the invoice's current state: status (created
// / processing / hold / success / failure / reversed / expired),
// card and payment-system details, and the refund history.
//
// The docs position it as a resynchronization tool: "do not use the
// service as the main mechanism for checking an invoice's status after
// an operation" — prefer webhooks, and call this when you suspect you
// missed one (see also [Client.PollInvoice]).
// https://monobank.ua/api-docs/acquiring/methods/ia/get--api--merchant--invoice--status
func (c *Client) InvoiceStatus(ctx context.Context, invoiceID string) (*InvoiceStatusResponse, error) {
	if invoiceID == "" {
		return nil, ErrEmptyID
	}
	q := url.Values{}
	q.Set("invoiceId", invoiceID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/invoice/status?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out InvoiceStatusResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// CancelInvoice cancels (or partially refunds) a paid invoice. Pass
// Amount < the original amount for a partial refund. A zero Amount is
// left off the wire, which the docs define as a full refund: when you
// compute a partial amount, check that it is positive before the call,
// or a bug that yields 0 refunds everything. ExtRef is an optional
// identifier in your system (it ends up in the operation status).
//
// [ErrNilRequest] and [ErrInvalidAmount] (a negative Amount) are
// returned before anything is sent. An [*monobank.APIError] with a 4xx
// status means the bank refused the refund; WRONG_CANCEL_AMOUNT also
// covers a payment that was already cancelled. After any other error,
// a timeout or a 5xx included, the refund may have been made: look for
// your ExtRef in the CancelList of [Client.InvoiceStatus] before
// sending it again. A response with Status processing means the refund
// was accepted and is not finished yet.
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--cancel
func (c *Client) CancelInvoice(ctx context.Context, in *CancelRequest) (*CancelResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if in.Amount < 0 {
		return nil, fmt.Errorf("%w: %d", ErrInvalidAmount, in.Amount)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/api/merchant/invoice/cancel", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out CancelResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// FinalizeInvoice finalizes (captures) a hold invoice — captures the
// previously authorized amount. You may pass Amount less than the
// original — only that amount is then captured from the card, the
// remainder of the authorized funds is released (partial
// finalization). The current docs mark Amount as required; see
// [FinalizeRequest.Amount]. Items are needed for fiscalization when
// the finalized amount differs from the original payment.
//
// [ErrNilRequest] and [ErrInvalidAmount] (a negative Amount) are
// returned before anything is sent. An [*monobank.APIError] with a 4xx
// status means the bank refused to finalize. After any other error, a
// timeout or a 5xx included, the hold may have been captured: check
// [Client.InvoiceStatus] before sending it again; an invoice still in
// status hold was not finalized.
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--finalize
func (c *Client) FinalizeInvoice(ctx context.Context, in *FinalizeRequest) (*FinalizeResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if in.Amount < 0 {
		return nil, fmt.Errorf("%w: %d", ErrInvalidAmount, in.Amount)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/api/merchant/invoice/finalize", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out FinalizeResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// RemoveInvoice invalidates an unpaid invoice. After that the
// checkout page stops working. To cancel an ALREADY paid invoice
// use [Client.CancelInvoice] (refund).
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--remove
func (c *Client) RemoveInvoice(ctx context.Context, invoiceID string) error {
	if invoiceID == "" {
		return ErrEmptyID
	}
	body, err := json.Marshal(RemoveRequest{InvoiceID: invoiceID})
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/api/merchant/invoice/remove", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.c.Do(req, nil, http.StatusOK)
}

// FiscalChecks returns the fiscal checks attached to an invoice
// (fiscalized via Checkbox, monopay or Vchasno.Kasa — see
// [FiscalizationSource]). One invoice may have multiple checks: a
// sale and a return.
// https://monobank.ua/api-docs/acquiring/extras/prro/get--api--merchant--invoice--fiscal-checks
func (c *Client) FiscalChecks(ctx context.Context, invoiceID string) ([]FiscalCheck, error) {
	if invoiceID == "" {
		return nil, ErrEmptyID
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
	var out FiscalChecksResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out.Checks, nil
}

// Receipt returns the base64-encoded PDF receipt for an invoice. If
// email is non-empty, the bank also sends a copy by email. The docs
// note that this method does not work with a test token.
//
// With an email the request is sent once, without the client's
// automatic retries: it is a GET, but it makes the bank send a letter,
// and a retry after a 5xx the bank had already acted on would send the
// customer a second one. An [*monobank.APIError] with a 4xx status
// means no letter was sent. After any other error, a timeout or a 5xx
// included, the letter may have been sent; call again without email to
// get the PDF, and repeat the email only if a second letter is
// acceptable. Without an email the call is retried as usual.
// https://monobank.ua/api-docs/acquiring/methods/ia/get--api--merchant--invoice--receipt
func (c *Client) Receipt(ctx context.Context, invoiceID, email string) (*ReceiptResponse, error) {
	if invoiceID == "" {
		return nil, ErrEmptyID
	}
	q := url.Values{}
	q.Set("invoiceId", invoiceID)
	if email != "" {
		q.Set("email", email)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/invoice/receipt?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	do := c.c.Do
	if email != "" {
		do = c.doOnce
	}
	var out ReceiptResponse
	if err := do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// doOnce sends req like c.c.Do but never retries it, for a GET with a
// side effect: the root client decides retries by HTTP method alone.
// It works on a copy of the client, which shares the transport,
// limiter and hooks, so the caller's client keeps its retry policy.
func (c *Client) doOnce(req *http.Request, v any, expectedStatusCodes ...int) error {
	once := c.c
	monobank.WithRetry(1, 0, 0)(&once)

	return once.Do(req, v, expectedStatusCodes...)
}

// PaymentDirect charges a card by its raw details (raw PAN/exp/CVV).
// CAUTION: requires PCI DSS certification — your environment must
// be allowed to handle card data. If not, use [Client.CreateInvoice]
// (where Mono collects the card data for you).
// https://monobank.ua/api-docs/acquiring/methods/ia/post--api--merchant--invoice--payment-direct
func (c *Client) PaymentDirect(ctx context.Context, in *PaymentDirectRequest) (*PaymentDirectResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/api/merchant/invoice/payment-direct", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out PaymentDirectResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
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
// Described only in the older ReDoc spec: monobank.ua/api-docs has
// no page for this endpoint.
// https://api.monobank.ua/docs/acquiring.html#tag/Vyklyki-dlya-mercha-z-rozshyrenym-dostupom/paths/~1api~1merchant~1invoice~1sync-payment/post
func (c *Client) SyncPayment(ctx context.Context, in *SyncPaymentRequest) (*SyncPaymentResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"/api/merchant/invoice/sync-payment", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out SyncPaymentResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
