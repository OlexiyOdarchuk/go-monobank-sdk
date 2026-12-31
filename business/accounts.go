package business

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// Accounts returns every account of the company, one row per account
// (a company may hold several accounts in the same currency).
//
// A row without an iban, a currency or a balance, or with null for it or 0 for
// the currency, is an error wrapping [monobank.ErrEmptyResponse] that names the row, counting from
// 1: a balance nobody sent is not returned as 0.
// https://corp-api.monobank.ua/docs/#operation/get-all-accounts
func (c *Client) Accounts(ctx context.Context) (Accounts, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/ext/v1/accounts", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var rows []accountAnswer
	if err := c.do(req, &rows, http.StatusOK); err != nil {
		return nil, err
	}
	out := make(Accounts, len(rows))
	for i, row := range rows {
		acc, missing := row.account()
		if missing != "" {
			return nil, seen.Missing("[]."+missing, noFieldError(inRow(missing, i)))
		}
		out[i] = acc
	}

	return out, nil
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
// A day without a balance, or with null for it, is an error wrapping
// [monobank.ErrEmptyResponse] that names the row, counting from 1.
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
	var rows []balancePointAnswer
	if err := c.do(req, &rows, http.StatusOK); err != nil {
		return nil, err
	}
	out := make([]BalancePoint, len(rows))
	for i, row := range rows {
		if !row.Balance.set {
			return nil, seen.Missing("[].balance", noFieldError(inRow("balance", i)))
		}
		out[i] = row.BalancePoint
		out[i].Balance = row.Balance.value
	}

	return out, nil
}

func checkPathID(field, id string) error {
	if pathid.Invalid(id) {
		return fmt.Errorf("%w: %s is empty or blank", ErrInvalidRequest, field)
	}
	return nil
}
