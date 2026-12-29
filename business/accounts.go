package business

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
)

// Accounts returns every account of the company, one row per account
// (a company may hold several accounts in the same currency).
// https://corp-api.monobank.ua/docs/#operation/get-all-accounts
func (c *Client) Accounts(ctx context.Context) (Accounts, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/ext/v1/accounts", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out Accounts
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out, nil
}

// Account returns a single account by its IBAN. Handy when you need
// the current balance for a specific account without fetching the
// full list via [Client.Accounts].
// An empty or blank IBAN returns [ErrInvalidRequest] before sending.
// https://corp-api.monobank.ua/docs/#operation/get-account
func (c *Client) Account(ctx context.Context, iban string) (*Account, error) {
	if err := checkPathID("iban", iban); err != nil {
		return nil, err
	}
	uri := "/ext/v1/accounts/" + url.PathEscape(iban)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out Account
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// AccountBalances returns the history of daily account balances for
// a period. dateFrom / dateTo are ISO-8601 dates (YYYY-MM-DD), bounds
// inclusive. The IsFinal field in the response indicates whether the
// balance for that date may still change (for the last date within
// the business day it is false).
// An empty or blank IBAN returns [ErrInvalidRequest] before sending.
// https://corp-api.monobank.ua/docs/#operation/get-account-balances
func (c *Client) AccountBalances(ctx context.Context, iban, dateFrom, dateTo string) ([]BalancePoint, error) {
	if err := checkPathID("iban", iban); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("dateFrom", dateFrom)
	q.Set("dateTo", dateTo)
	uri := "/ext/v1/accounts/" + url.PathEscape(iban) + "/balances?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out []BalancePoint
	if err := c.c.Do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out, nil
}

func checkPathID(field, id string) error {
	if pathid.Invalid(id) {
		return fmt.Errorf("%w: %s is empty or blank", ErrInvalidRequest, field)
	}
	return nil
}
