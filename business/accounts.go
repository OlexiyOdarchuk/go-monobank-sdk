package business

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// Accounts returns every account of the company, one row per account
// (a company may hold several accounts in the same currency).
//
// A row that cannot be read is left out, and a [monobank.RowError] comes beside
// the others. So is one without an iban, a currency or a balance, or with null
// for it or 0 for the currency: a balance nobody sent is not returned as 0. The
// error then wraps [monobank.ErrEmptyResponse] too.
// https://corp-api.monobank.ua/docs/#operation/get-all-accounts
func (c *Client) Accounts(ctx context.Context) (Accounts, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/ext/v1/accounts", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var list rowerr.List[accountAnswer]
	if err := c.do(req, &list, http.StatusOK); err != nil {
		return nil, err
	}
	out := make(Accounts, len(list.Rows))
	for i, row := range list.Rows {
		out[i], _ = row.account()
	}

	return out, seen.Rows(lostRows("", list.Lost))
}

// Account returns a single account by its IBAN. Handy when you need
// the current balance for a specific account without fetching the
// full list via [Client.Accounts].
// What has not the form of an IBAN returns [ErrInvalidRequest] before sending.
//
// An answer without the iban, the currency or the balance, or with null for it
// or 0 for the currency, is an error wrapping [monobank.ErrEmptyResponse].
// https://corp-api.monobank.ua/docs/#operation/get-account
func (c *Client) Account(ctx context.Context, iban string) (*Account, error) {
	if err := checkIBAN("iban", iban); err != nil {
		return nil, err
	}
	uri := "/ext/v1/accounts/" + url.PathEscape(iban)
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var answer accountAnswer
	if err := c.do(req, &answer, http.StatusOK); err != nil {
		return nil, err
	}
	out, missing := answer.account()
	if missing != "" {
		return nil, seen.Missing(missing, noFieldError(missing))
	}

	return &out, nil
}

// AccountBalances returns the history of daily account balances for
// a period. dateFrom / dateTo are ISO-8601 dates (YYYY-MM-DD), bounds
// inclusive. The IsFinal field in the response indicates whether the
// balance for that date may still change (for the last date within
// the business day it is false).
// What has not the form of an IBAN returns [ErrInvalidRequest] before sending, and so
// does a date that is not YYYY-MM-DD or does not exist, or a dateTo before
// dateFrom.
//
// A day that cannot be read, or without a balance, is left out, and a
// [monobank.RowError] comes beside the others, as in [Client.Accounts].
// https://corp-api.monobank.ua/docs/#operation/get-account-balances
func (c *Client) AccountBalances(ctx context.Context, iban, dateFrom, dateTo string) ([]BalancePoint, error) {
	if err := checkIBAN("iban", iban); err != nil {
		return nil, err
	}
	if err := checkPeriod("dateFrom", dateFrom, "dateTo", dateTo); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("dateFrom", dateFrom)
	q.Set("dateTo", dateTo)
	uri := "/ext/v1/accounts/" + url.PathEscape(iban) + "/balances?" + q.Encode()

	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var list rowerr.List[balancePointAnswer]
	if err := c.do(req, &list, http.StatusOK); err != nil {
		return nil, err
	}
	out := make([]BalancePoint, len(list.Rows))
	for i, row := range list.Rows {
		out[i] = row.BalancePoint
		out[i].Balance = row.Balance.value
	}

	return out, seen.Rows(lostRows("", list.Lost))
}

func checkPathID(field, id string) error {
	if pathid.Invalid(id) {
		return fmt.Errorf("%w: %s is empty or blank", ErrInvalidRequest, field)
	}
	return nil
}
