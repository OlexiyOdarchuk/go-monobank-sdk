package personal

import (
	"context"
	"iter"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
)

// TransactionsRangeIter is the streaming variant of
// [Client.TransactionsRange]. Instead of accumulating every
// transaction in memory and returning them as a single slice, the
// iterator yields one transaction at a time and only pulls the next
// 31-day window when the current one is exhausted. Windows that hit
// the observed 500-rows-per-response cap are drained transparently
// (see [bank.DrainWindow]).
//
//	for tx, err := range cli.TransactionsRangeIter(ctx, accID, from, to) {
//	    if err != nil { return err }
//	    process(tx)
//	}
//
// The win is memory on quarterly / annual ranges. Requests are paced
// the same way as in [Client.TransactionsRange]
// ([monobank.WithStatementPacing]); transactions already yielded stay
// with the caller when a later request fails.
//
// A zero to means "until now". Bounds are counted as in
// [Client.TransactionsRange]; if to is before from, the iterator yields
// nothing and stops without an error.
func (c *Client) TransactionsRangeIter(ctx context.Context, accountID string,
	from, to time.Time) iter.Seq2[bank.Transaction, error] {

	return func(yield func(bank.Transaction, error) bool) {
		if to.IsZero() {
			to = c.clock()
		}
		_, err := statement.Range(ctx, from, to, c.statementFetcher(ctx, accountID),
			func(tx bank.Transaction) bool { return yield(tx, nil) })
		if err != nil {
			_ = yield(bank.Transaction{}, err)
		}
	}
}
