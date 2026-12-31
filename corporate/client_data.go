package corporate

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ClientInfo returns the data of the client whose access was granted
// via requestID. For a monoID grant use [Client.MonoID].
// Per the spec Name is the client's surname and first
// name with [auth.PermPI] and a shortened name without it, so a
// non-empty Name does not mean that the permission was granted.
//
// Per the spec the permissions also decide which fields come back:
// account balance and creditLimit only with [auth.PermSt] or
// [auth.PermFOP] (with "S" or "F" alone, [auth.PermAccountList] or
// [auth.PermFOPList], the accounts come without them, see
// [bank.Account.HasBalance]), and isAdult only with "A" ([auth.PermAdult];
// [bank.ClientInfo.IsAdult] stays nil without it). The spec does not require
// clientId either, so an empty ID is not an error here. A grant with only
// [auth.PermMonoID] gives none of these fields; read it with [Client.MonoID].
//
// requestID is required: empty, blank, or with spaces at its ends or a control
// character, it returns [ErrEmptyID] and nothing is sent. An answer
// without permissions, which the spec requires, is an error wrapping
// monobank.ErrEmptyResponse; the [bank.ClientInfo] beside it holds what could
// be read. An optional field of an unexpected JSON type reads as absent; a list
// of accounts, jars or managed clients, or an id in it, that cannot be read is
// an error. For permission "c" (Checkbox) the spec says that the answer has
// a format of its own and does not describe it, so it may end in that error.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1client-info/get
func (c *Client) ClientInfo(ctx context.Context, requestID string) (*bank.ClientInfo, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	var out bank.ClientInfo
	if err := c.clientInfo(ctx, requestID, lenient.Into(&out, lenient.ClientInfo("permissions")...)); err != nil {
		return nil, err
	}
	if err := requireField(seen, "permissions", out.Permissions); err != nil {
		return &out, err
	}

	return &out, nil
}

func (c *Client) clientInfo(ctx context.Context, requestID string, out any) error {
	if err := checkRequestID(requestID); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/personal/client-info", http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.do(req, c.authMaker.New(requestID), out, http.StatusOK)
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
// A from that is not after 1970-01-01 UTC (an unset one), and a to that is not after from in whole seconds or is more than 2682000 s
// after it, is an error matching [bank.ErrInvalidTimeRange], and nothing is
// sent. A period with a zero to is not checked: it ends by the bank's clock.
//
// The spec gives no rate limit for this call. All statement calls share one
// key of a monobank.KeyedLimiter; to limit each client separately, set
// a key per requestID and accountID with monobank.WithLimiterKey.
//
// An empty or blank accountID returns [ErrEmptyID] and nothing is sent. So
// does a requestID that is empty, blank, or has spaces at its ends or a
// control character.
// accountID is escaped into the path. An id that escaping changes
// (with "/", "%" or a space; the ids the bank issues have none) goes
// out escaped but is signed unescaped, and the spec does not say
// which form the bank verifies: see [auth.Corp.SetAuth].
//
// An answer of null, not a list, is an error wrapping
// [monobank.ErrEmptyResponse]. A row without id, time or amount, which the
// spec requires, is an error that names its place in the answer. A
// row whose id or time cannot be read is an error too. One with an amount
// or a currency code that cannot be read is left out, and the other rows come
// with an error matching [bank.ErrStatementRowsUnreadable]. Another field of an
// unexpected JSON type reads as absent.
//
// The rows do not carry the account currency, so Amount and Balance
// may come with a zero Code; [bank.Transaction] says when, and
// [bank.Transactions.SetAccountCurrency] sets it.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1statement~1{account}~1{from}~1{to}/get
func (c *Client) Transactions(ctx context.Context, requestID, accountID string, from, to time.Time) (bank.Transactions, error) {
	page, err := c.statementPage(ctx, requestID, accountID, from, to)
	if err != nil {
		return nil, err
	}

	return page.Rows, page.Refused()
}

func (c *Client) statementPage(ctx context.Context, requestID, accountID string, from, to time.Time) (*statement.Page, error) {
	if err := checkAccountID(accountID); err != nil {
		return nil, err
	}
	if err := checkRequestID(requestID); err != nil {
		return nil, err
	}
	if err := checkPeriod(from, to); err != nil {
		return nil, err
	}
	uri := "/personal/statement/" + url.PathEscape(accountID) +
		"/" + strconv.FormatInt(from.Unix(), 10)
	if !to.IsZero() {
		uri += "/" + strconv.FormatInt(to.Unix(), 10)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	out := new(statement.Page)
	if err := c.do(req, c.authMaker.New(requestID), out, http.StatusOK); err != nil {
		return nil, err
	}

	return out, nil
}

// TransactionsRange paginates [Client.Transactions] over an
// arbitrary range and returns the newest transaction first. It slices
// the range into consecutive [bank.MaxStatementWindow] windows and reads
// them from to backwards.
//
// An invalid accountID or requestID returns [ErrEmptyID], before the range is
// looked at.
//
// A zero to means "until now", as in [Client.Transactions]. Both bounds
// are inclusive and counted in whole Unix seconds, as the API counts
// them: fractions of a second are dropped, and to equal to from returns
// the transactions of that second. If from is not after 1970-01-01 UTC or to is before from (with a
// zero to, if from is in the future), the error matches
// [bank.ErrInvalidTimeRange] and nothing is fetched.
//
// A to more than an hour ahead of the clock is cut to that hour, because
// the bank refuses a window that starts in the future; a from past it is
// [bank.ErrInvalidTimeRange]. So if the clock is more than an hour behind,
// rows newer than that hour are not returned, and there is no error, even
// when to comes from elsewhere (a webhook, a database, the last row).
//
// On error the transactions fetched before the failure are returned
// together with the error, so a caller can keep them. Rows come newest
// first, so only rows at the time of the last one or older are missing:
// call again with the same from and with to set to the time of the last
// row, and drop the rows of that second you already have.
//
// The rows that cannot be read are left out, and an error matching
// [bank.ErrStatementRowsUnreadable] comes at the end, after the rest of the
// range. If the error matches nothing else, no other row is missing, and there
// is no need to call again.
//
// A 400 "Value field 'to' out of bounds" can mean the window ends
// before the account was opened, according to the corporate spec.
// The SDK returns this error even after delivering rows because it
// cannot reliably distinguish the end of history from an invalid range.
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
// both ends, so the next window ends a second before the previous one
// starts. No request has from equal to to, which the spec answers with
// 400 ("Value 'to' must be greater than 'from'").
func (c *Client) TransactionsRange(ctx context.Context, requestID, accountID string, from, to time.Time) (bank.Transactions, error) {
	if err := checkAccountID(accountID); err != nil {
		return nil, err
	}
	if err := checkRequestID(requestID); err != nil {
		return nil, err
	}
	now := c.clock()
	if to.IsZero() {
		to = now
	}
	var all bank.Transactions
	_, err := statement.Range(ctx, from, to, now, c.statementFetcher(ctx, requestID, accountID),
		func(tx bank.Transaction) bool {
			all = append(all, tx)

			return true
		})

	return all, err
}

func (c *Client) statementFetcher(ctx context.Context, requestID, accountID string) bank.StatementFetcher {
	return func(from, to time.Time) (bank.Transactions, error) {
		page, err := c.statementPage(ctx, requestID, accountID, from, to)
		if err != nil {
			return nil, err
		}

		return page.All, nil
	}
}
