package corporate

import (
	"context"
	"iter"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
)

// TransactionsRangeIter is the streaming variant of
// [Client.TransactionsRange]. Same shape as the personal client, but
// requires requestID (the client must have approved access, see
// [Client.Auth]).
//
//	for tx, err := range cli.TransactionsRangeIter(ctx, reqID, accID, from, to) {
//	    if err != nil { return err }
//	    process(tx)
//	}
//
// A zero to means "until now". Bounds are counted as in
// [Client.TransactionsRange]; if to is before from, the iterator yields
// nothing and stops without an error.
func (c *Client) TransactionsRangeIter(ctx context.Context, requestID, accountID string,
	from, to time.Time) iter.Seq2[bank.Transaction, error] {

	return func(yield func(bank.Transaction, error) bool) {
		if to.IsZero() {
			to = c.clock()
		}
		_, err := statement.Range(ctx, from, to, c.statementFetcher(ctx, requestID, accountID),
			func(tx bank.Transaction) bool { return yield(tx, nil) })
		if err != nil {
			_ = yield(bank.Transaction{}, err)
		}
	}
}
