package acquiring

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keyfetch"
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

	return readObject(c, req, new(MerchantDetails), askedFor{}, "merchantId")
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

	return readList(c, req, askedFor{}, fieldList, true, func(rows []Employee) *EmployeeList { return &EmployeeList{List: rows} })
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
	keyfetch.Bind(req)

	return readObject(c, req, new(ServerKey), askedFor{}, "key")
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

	return readList(c, req, askedFor{}, fieldList, true, func(rows []Submerchant) *SubmerchantList { return &SubmerchantList{List: rows} })
}

// ErrInvalidPeriod is returned by [Client.Statement], before any
// request is sent, when from is zero or before 1970 (the docs require
// from as a Unix timestamp) or is after a non-zero to. The lists of
// subscriptions and of their payments return it for a DateTo before DateFrom.
var ErrInvalidPeriod = errors.New("acquiring: invalid period")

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
// To look for a payment whose response was lost, see "Unknown outcomes" in
// the package documentation. An answer without the list is an error and not an
// empty statement.
//
// A row whose ID, status, amount or currency cannot be read, or one of its
// refunds, is left out, and the other rows are returned with an error that has
// a [monobank.RowError] for it. Such a statement is not complete: do not
// give it to [ReconcileStatement], which would take the payment for one that the
// bank does not have. Any other field that cannot be read is empty.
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
	_, err = fetch(c, req, askedFor{}, func(o object) (*StatementResponse, error) {
		rows, err := o.list(fieldList, true)
		if err != nil {
			return nil, err
		}
		out.List, err = readRows(fieldList, fieldInvoiceID, askedFor{}, rows, readStatementRow)

		return &out, err
	}, fieldList)

	return out.List, err
}
