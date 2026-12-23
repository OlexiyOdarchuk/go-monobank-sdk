package corporate

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
)

// ClientInfo returns the data of the client whose access was granted
// via requestID. Per the spec, "if the client has not granted the
// right to read their personal data, only the list of accounts is
// returned" — so Accounts comes back regardless of [auth.PermPI],
// which is what fills Name.
//
// Per the spec the permissions also decide which fields come back:
// account balance and creditLimit only with [auth.PermSt] or
// [auth.PermFOP] (with "S" or "F" alone, [auth.PermAccountList] or
// [auth.PermFOPList], the accounts come without them, see
// [bank.Account.HasBalance]), and isAdult only with "A" ([auth.PermAdult];
// [bank.ClientInfo.IsAdult] stays nil without it).
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1client-info/get
func (c *Client) ClientInfo(ctx context.Context, requestID string) (*bank.ClientInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/personal/client-info", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out bank.ClientInfo
	if err := c.do(req, c.authMaker.New(requestID), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// Transactions returns the statement for one of the accounts whose
// access was granted via requestID. The spec caps one call at "31
// days + 1 hour (2682000 seconds)"; monobank support (December 2026)
// said that limit is exact and does not depend on summer time. The
// SDK's range helpers slice by the more conservative
// [bank.MaxStatementWindow] — for wider ranges use
// [Client.TransactionsRange].
//
// A zero to omits the {to} path segment; per the spec the bank then
// uses the current time ("if not exist, will be using current
// time").
//
// accountID is escaped into the path. An id that escaping changes
// (with "/", "%" or a space; the ids the bank issues have none) goes
// out escaped but is signed unescaped, and the spec does not say
// which form the bank verifies: see [auth.Corp.SetAuth].
//
// The rows do not carry the account currency, so Amount and Balance
// may come with a zero Code; [bank.Transaction] says when, and
// [bank.Transactions.SetAccountCurrency] sets it.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1statement~1{account}~1{from}~1{to}/get
func (c *Client) Transactions(ctx context.Context, requestID, accountID string, from, to time.Time) (bank.Transactions, error) {
	uri := "/personal/statement/" + url.PathEscape(accountID) +
		"/" + strconv.FormatInt(from.Unix(), 10)
	if !to.IsZero() {
		uri += "/" + strconv.FormatInt(to.Unix(), 10)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out bank.Transactions
	if err := c.do(req, c.authMaker.New(requestID), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return out, nil
}

// TransactionsRange paginates [Client.Transactions] over an
// arbitrary range, slicing it into consecutive
// [bank.MaxStatementWindow] windows and concatenating the results.
// A zero to means "until now", as in [Client.Transactions]. Both bounds
// are inclusive and counted in whole Unix seconds, as the API counts
// them: fractions of a second are dropped, and to equal to from returns
// the transactions of that second. If to is before from, it returns
// nil, nil.
//
// On error the transactions fetched before the failure are returned
// together with the error, so a caller can keep them. Do not resume
// from the last one: rows come newest first within a window, so a
// window that failed part-way is missing its oldest rows. Retry from
// the start of that window (a failed request's error names it, and
// from itself always works) and drop the duplicates by
// [bank.Transaction.ID].
//
// When one second holds [bank.StatementMaxRows] transactions or more,
// a retry does not help: the rest of that second cannot be fetched, and
// the error matches [bank.ErrStatementOverflow] (see
// [bank.DrainWindow]).
//
// Unlike the personal API, the corporate spec states no per-call rate
// limit for the statement, so consecutive windows are not paced.
//
// Consecutive windows do not overlap: the API window is inclusive on
// both ends, so the next window starts a second after the previous one
// ends. No request has from equal to to, which the spec answers with
// 400 ("Value 'to' must be greater than 'from'").
func (c *Client) TransactionsRange(ctx context.Context, requestID, accountID string, from, to time.Time) (bank.Transactions, error) {
	if to.IsZero() {
		to = c.clock()
	}
	var all bank.Transactions
	_, err := statement.Range(ctx, from, to, c.statementFetcher(ctx, requestID, accountID),
		func(tx bank.Transaction) bool {
			all = append(all, tx)

			return true
		})

	return all, err
}

func (c *Client) statementFetcher(ctx context.Context, requestID, accountID string) bank.StatementFetcher {
	return func(from, to time.Time) (bank.Transactions, error) {
		return c.Transactions(ctx, requestID, accountID, from, to)
	}
}
