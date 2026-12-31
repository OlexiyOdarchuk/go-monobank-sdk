package openbanking

import (
	"context"
	"errors"
	"iter"
	"slices"
	"sync/atomic"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// ErrRepeatedPage is the error of [Client.TransactionsAll] when the bank's
// link to the next page leads to one that was already read. Following it
// would never end.
var ErrRepeatedPage = errors.New("openbanking: the next statement page was already read")

// TransactionsAll iterates over the entries of every page of a statement,
// reading the pages one by one with [Client.Transactions]: of each page the
// booked entries, then the pending ones. An entry does not say which of the
// two it is, so ask for them apart, by opts.BookingStatus, if it matters.
//
//	for tx, err := range cli.TransactionsAll(ctx, accountID, opts) {
//		if err != nil {
//			return err
//		}
//		process(tx)
//	}
//
// An entry that cannot be read, see [Client.Transactions], gives a
// [monobank.RowError] after the entries of its page, and the iteration goes on.
// The loop above stops there; to read the rest, go on after such an error.
//
// A failed page gives one error, after the entries of the pages before it,
// and ends the iteration: what was read is then a part of the statement. That
// is also so when ctx ends, which is checked before each page, for a link
// without a pageId ([ErrUnreadablePageLink]) and for one that leads back to a
// page already read ([ErrRepeatedPage]); the entries of the page with such a
// link are given first. A page without entries is not the last one if it has
// a link.
//
// To stop early, use an ordinary break: no further page is read. Each loop
// starts anew, from opts.PageID if it is set. An id set with
// [ContextWithRequestID] goes with the first page of the first loop, and every
// other request has its own. Every page is a request, and a consent has a budget of them, see "Rate
// limits" in the package documentation.
//
// The method is not in [API], so that implementations of that interface keep
// compiling.
func (c *Client) TransactionsAll(
	ctx context.Context, accountID string, opts TransactionsOptions,
) iter.Seq2[Transaction, error] {
	var pinUsed atomic.Bool

	return func(yield func(Transaction, error) bool) {
		ctx, opts := ctx, opts
		if pinUsed.Swap(true) {
			ctx = ownRequestID(ctx)
		}
		read := map[string]bool{opts.PageID: true}
		for {
			if err := nilctx.Err(ctx); err != nil {
				_ = yield(Transaction{}, err)

				return
			}
			// A page may come together with an error about its link or its rows.
			page, err := c.Transactions(ctx, accountID, opts)
			if page != nil && page.Transactions != nil {
				for _, tx := range slices.Concat(page.Transactions.Booked, page.Transactions.Pending) {
					if !yield(tx, nil) {
						return
					}
				}
			}
			rows := rowerr.Of(err)
			for _, row := range rows {
				if !yield(Transaction{}, row) {
					return
				}
			}
			if err != nil && rows == nil {
				_ = yield(Transaction{}, err)

				return
			}
			next, ok := NextPageID(page)
			if !ok {
				return
			}
			if read[next] {
				_ = yield(Transaction{}, ErrRepeatedPage)

				return
			}
			read[next] = true
			opts.PageID = next
			ctx = ownRequestID(ctx)
		}
	}
}
