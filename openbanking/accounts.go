package openbanking

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/limitkey"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// accountsPath is the account-information collection.
const accountsPath = pathPrefix + "/v2/accounts"

// AccountsResponse wraps the account list. [AccountList] rather than
// a plain slice so that logging it stays redacted.
type AccountsResponse struct {
	Accounts AccountList `json:"accounts"`
}

// BalancesResponse is the result of [Client.Balances].
type BalancesResponse struct {
	Account  AccountReference `json:"account"`
	Balances []Balance        `json:"balances"`
}

// TransactionsResponse is one page of a statement, plus the account
// it belongs to.
type TransactionsResponse struct {
	Account AccountReference `json:"account"`
	// Transactions is absent when the page carries no entries.
	Transactions *AccountReport `json:"transactions,omitempty"`
}

// Accounts lists the accounts a consent unlocks;
// [AccountDetails.ResourceID] is the identifier the other two
// account-information calls take. The spec does not state how the
// list relates to the rights the consent granted, so do not assume
// every account here also carries [AccessBalances].
//
// Set opts.WithBalance to have the balances embedded instead of
// calling [Client.Balances] per account — one request against
// frequencyPerDay instead of N+1.
//
// An account without a resourceId is left out, and so is a balance that
// [Client.Balances] would leave out. The error then wraps [ErrUnreadableRow] and
// comes beside the accounts that could be read, so look at the list also when
// there is an error. It has a [monobank.RowError] for each account. After a lost
// balance [errors.As] finds none: an account in the list is not whole then. Another field of an account that cannot be read is
// empty.
func (c *Client) Accounts(ctx context.Context, opts AccountsOptions) (AccountList, error) {
	if isBlank(opts.ConsentID) {
		return nil, ErrMissingConsentID
	}
	psuIP, err := psuIPv4(opts.PSUIPAddress)
	if err != nil {
		return nil, err
	}
	opts.PSUIPAddress = psuIP
	uri := accountsPath
	if opts.WithBalance {
		uri += "?withBalance=true"
	}
	req, err := http.NewRequestWithContext(limitkey.With(ctx, opts.ConsentID), http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	opts.apply(req.Header)

	out, err := read[accountsWire](c, req, "accounts")
	if out == nil {
		return nil, err
	}
	accounts, _ := out.read()

	return accounts.Accounts, err
}

// Balances returns every balance of one account. accountID is the
// [AccountDetails.ResourceID] from [Client.Accounts], not an IBAN.
//
// The consent must grant [AccessBalances] on that account. The spec
// does not say whether a consent without that right is refused or
// simply answered with nothing, so handle both.
//
// A balance is left out when its balanceAmount has no currency or an amount
// that is not a number in the form of the spec, or when its
// creditLimitIncluded is neither true nor false. The error then has a
// [monobank.RowError] for each, which wraps [ErrUnreadableRow], and comes beside the balances that could be read, so look
// at the result also when there is an error. Another field that cannot be read
// is empty.
func (c *Client) Balances(ctx context.Context, accountID string, opts AccountOptions) (*BalancesResponse, error) {
	if badID(accountID) {
		return nil, ErrEmptyID
	}
	if isBlank(opts.ConsentID) {
		return nil, ErrMissingConsentID
	}
	psuIP, err := psuIPv4(opts.PSUIPAddress)
	if err != nil {
		return nil, err
	}
	opts.PSUIPAddress = psuIP
	uri := accountsPath + "/" + url.PathEscape(accountID) + "/balances"
	req, err := http.NewRequestWithContext(limitkey.With(ctx, opts.ConsentID), http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	opts.apply(req.Header)

	out, err := read[balancesWire](c, req, "account", "balances")
	if out == nil {
		return nil, err
	}
	balances, _ := out.read()

	return balances, err
}

// Transactions returns one page of an account's statement. The
// consent must grant [AccessTransactions] on that account.
//
// opts.BookingStatus is mandatory: empty is [ErrMissingBookingStatus], and
// a value other than the three constants is [ErrInvalidRequest], nothing
// sent. Settled entries come in Transactions.Booked. Pending ones are read
// from the list the Berlin Group standard names, which the bank does not
// document: see [AccountReport.Pending]. A field of an entry that does not
// have the form of the spec is left empty, and the page is still returned:
// see [Transaction.UnmarshalJSON]. An entry that is not an object at all is left
// out, and the error beside the page has a [monobank.RowError] for it, which
// wraps [ErrUnreadableRow].
//
// Paging is cursor-based: when Transactions.Links.Next is set, pull its
// pageId query parameter (see [NextPageID]) into opts.PageID and repeat
// the call. When the address of that link gives no pageId, Transactions
// returns the page together with [ErrUnreadablePageLink]: its entries are
// good, and the entries of the pages after it are missing.
func (c *Client) Transactions(
	ctx context.Context, accountID string, opts TransactionsOptions,
) (*TransactionsResponse, error) {
	if badID(accountID) {
		return nil, ErrEmptyID
	}
	if isBlank(opts.ConsentID) {
		return nil, ErrMissingConsentID
	}
	if opts.BookingStatus == "" {
		return nil, ErrMissingBookingStatus
	}
	if err := checkBookingStatus(opts.BookingStatus); err != nil {
		return nil, err
	}
	psuIP, err := psuIPv4(opts.PSUIPAddress)
	if err != nil {
		return nil, err
	}
	opts.PSUIPAddress = psuIP

	q := url.Values{}
	q.Set("bookingStatus", string(opts.BookingStatus))
	if !opts.DateFrom.IsZero() {
		q.Set("dateFrom", opts.DateFrom.String())
	}
	if !opts.DateTo.IsZero() {
		q.Set("dateTo", opts.DateTo.String())
	}
	if opts.PageID != "" {
		q.Set("pageId", opts.PageID)
	}

	uri := accountsPath + "/" + url.PathEscape(accountID) + "/transactions?" + q.Encode()
	req, err := http.NewRequestWithContext(limitkey.With(ctx, opts.ConsentID), http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	opts.apply(req.Header)

	wire, err := read[statementWire](c, req, "account")
	if wire == nil {
		return nil, err
	}
	page := wire.page()
	if _, ok := NextPageID(page); !ok && hasNextLink(page) {
		err = rowerr.End(err, ErrUnreadablePageLink)
	}

	return page, err
}

// NextPageID extracts the pageId cursor from a statement's next-page
// link, so callers do not have to parse the href by hand.
// [Client.TransactionsAll] reads all the pages and stops when the bank
// repeats one, which this loop does not:
//
//	for {
//		page, err := cli.Transactions(ctx, id, opts)
//		if err != nil {
//			return err
//		}
//		// … consume page.Transactions.Booked and .Pending …
//		next, ok := openbanking.NextPageID(page)
//		if !ok {
//			break
//		}
//		opts.PageID = next
//	}
//
// It reports false when the page has no such link, which makes it the last
// one, and also when the address of the link gives no pageId. The two differ
// in the error of [Client.Transactions]: the second is
// [ErrUnreadablePageLink]. The href may be absolute or relative; only its
// query is read.
func NextPageID(page *TransactionsResponse) (string, bool) {
	if !hasNextLink(page) {
		return "", false
	}
	href, _, _ := strings.Cut(page.Transactions.Links.Next.Href, "#")
	_, query, _ := strings.Cut(href, "?")
	// The error is about other parameters, or leaves the pageId out.
	values, _ := url.ParseQuery(query)
	id := values.Get("pageId")
	if isBlank(id) {
		return "", false
	}

	return id, true
}

// hasNextLink reports whether the bank says that there is a next page.
func hasNextLink(page *TransactionsResponse) bool {
	return page != nil && page.Transactions != nil && page.Transactions.Links.Next != nil
}
