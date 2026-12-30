package acquiring

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// MerchantDetails returns the merchant profile: id, name, EDRPOU
// (Ukrainian business registration code). Handy for smoke-testing
// the token.
// https://monobank.ua/api-docs/acquiring/methods/ia/get--api--merchant--details
func (c *Client) MerchantDetails(ctx context.Context) (*MerchantDetails, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/api/merchant/details", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out MerchantDetails
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// Employees lists the merchant's active employees (for example,
// tip recipients). IDs from this list go into
// CreateInvoiceRequest.TipsEmployeeID.
// Described only in the older ReDoc spec: monobank.ua/api-docs has no
// page for this endpoint, and its invoice pages no longer list
// tipsEmployeeId. The endpoint is absent from the current spec (v2412)
// and may stop working.
// https://api.monobank.ua/docs/acquiring.html#tag/Vyklyki-dlya-mercha/paths/~1api~1merchant~1employee~1list/get
//
// A slog JSON handler writes this slice as wire JSON. To keep the
// mask, log individual elements or just the count.
//
// Deprecated: the endpoint is gone from the current spec (v2412) and from
// monobank.ua/api-docs, so it can stop working at any time. The SDK keeps
// it, so existing callers still compile; do not build new code on it.
func (c *Client) Employees(ctx context.Context) ([]Employee, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/api/merchant/employee/list", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out EmployeeList
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out.List, nil
}

// PubKey returns the merchant public key (a base64-encoded PEM x.509
// ECDSA key on NIST P-256) used to verify acquiring webhook
// signatures. Parse the Key field via [ServerKey.Public] or
// [ParsePubKey] and cache it: the docs say the key can be cached and
// re-requested once verification with the current key stops working,
// rather than fetched on every webhook. Unlike /bank/sync, this is a
// separate key for the acquiring webhooks.
// https://monobank.ua/api-docs/acquiring/dev/webhooks/get--api--merchant--pubkey
func (c *Client) PubKey(ctx context.Context) (*ServerKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/api/merchant/pubkey", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ServerKey
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// Submerchants lists the submerchants configured under this
// merchant. Subm-Code is used in the Statement filter and in
// CreateInvoice.Code.
// https://monobank.ua/api-docs/acquiring/integrations/marketplace-and-agents/get--api--merchant--submerchant--list
//
// A slog JSON handler writes this slice as wire JSON. To keep the
// mask, log individual elements or just the count.
func (c *Client) Submerchants(ctx context.Context) ([]Submerchant, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/api/merchant/submerchant/list", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out SubmerchantList
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out.List, nil
}

// ErrInvalidPeriod is returned by [Client.Statement], before any
// request is sent, when from is zero or before 1970 (the docs require
// from as a Unix timestamp) or is after a non-zero to.
var ErrInvalidPeriod = errors.New("acquiring: invalid statement period")

// Statement returns the statement for the period for this merchant,
// ordered from the newest date to the oldest. from is required; a zero
// to means "up to now". A period the bank cannot accept is rejected
// locally with [ErrInvalidPeriod]. code (optional) filters by
// submerchant. Each row carries
// CancelList — the refund history for a specific invoice — and, for
// split payments, SplitReceiverList.
//
// A row alone does not prove a payment: its Status can also be hold,
// processing or failure, and only [StatusSuccess] means that the invoice
// was paid. No status shows a refund: refunds are only in the row's
// CancelList, so check it before you ship. A missing row proves nothing.
//
// To find an invoice whose create or payment response was lost, look at
// every row with your Reference, not only the first: several invoices can
// have one. Skip rows with [StatusFailure], each tells only about its own
// invoice, and follow [StatusHold] and [StatusProcessing] by their
// InvoiceID. Nothing found, or a failed read, still proves nothing: do not
// issue again, check later.
//
// The docs leave the value of Reference to the merchant, so a new one for
// every attempt, stored before sending, tells the attempts apart. Keep the
// link from the order to all its attempts and check every earlier one
// before a new attempt, or two payments of one order go unnoticed.
//
// The endpoint is not paginated: a very large range may need a higher
// [monobank.WithMaxResponseSize] than the default 64 MiB and a longer
// timeout than the default 60 s, through [monobank.WithHTTPClient].
// https://monobank.ua/api-docs/acquiring/methods/split/get--api--merchant--statement
//
// A slog JSON handler writes this slice as wire JSON. To keep the
// mask, log individual elements or just the count.
func (c *Client) Statement(ctx context.Context, from, to time.Time, code string) ([]StatementInvoice, error) {
	switch {
	case from.IsZero():
		return nil, fmt.Errorf("%w: from is required", ErrInvalidPeriod)
	case from.Unix() < 0:
		return nil, fmt.Errorf("%w: from is before 1970", ErrInvalidPeriod)
	case !to.IsZero() && from.After(to):
		return nil, fmt.Errorf("%w: from is after to", ErrInvalidPeriod)
	}
	q := url.Values{}
	q.Set("from", strconv.FormatInt(from.Unix(), 10))
	if !to.IsZero() {
		q.Set("to", strconv.FormatInt(to.Unix(), 10))
	}
	if code != "" {
		q.Set("code", code)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/statement?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out StatementResponse
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out.List, nil
}
