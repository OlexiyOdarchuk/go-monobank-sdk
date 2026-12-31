package corporate

import (
	"context"
	"iter"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
)

// TransactionsRangeIter is the streaming variant of
// [Client.TransactionsRange], in the same order: newest transaction
// first. Same shape as the personal client, but
// requires requestID (the client must have approved access, see
// [Client.Auth]).
//
//	for tx, err := range cli.TransactionsRangeIter(ctx, reqID, accID, from, to) {
//	    if err != nil { return err }
//	    process(tx)
//	}
//
// An invalid accountID or requestID yields one [ErrEmptyID], before the range is
// looked at, and stops.
//
// A zero to means "until now", read from the clock when each range
// over the sequence starts and fixed for that range. Bounds are counted as in
// [Client.TransactionsRange]; if from is not after 1970-01-01 UTC or to is before from, the
// iterator yields one error, which matches [bank.ErrInvalidTimeRange], and
// stops.
//
// A row that cannot be read, see [Client.Transactions], gives a
// [monobank.RowError] in the place of the row, or before the rows of its page if
// its time cannot be read, and the iterator goes on. Two pages can hold the same
// row without a time, which is then reported twice. The loop above stops at such
// an error and has not passed over a row; to read the rest, go on after it. Any
// other error is the last thing the iterator yields.
func (c *Client) TransactionsRangeIter(ctx context.Context, requestID, accountID string,
	from, to time.Time) iter.Seq2[bank.Transaction, error] {

	return func(yield func(bank.Transaction, error) bool) {
		if err := checkAccountID(accountID); err != nil {
			_ = yield(bank.Transaction{}, err)

			return
		}
		if err := checkRequestID(requestID); err != nil {
			_ = yield(bank.Transaction{}, err)

			return
		}
		// A local, so every range over the returned sequence reads the
		// clock again; assigning to the captured to would keep the
		// first range's now for good.
		now, end := c.clock(), to
		if end.IsZero() {
			end = now
		}
		_, err := statement.Range(ctx, from, end, now, c.statementFetcher(ctx, requestID, accountID),
			yield)
		if err != nil {
			_ = yield(bank.Transaction{}, err)
		}
	}
}
