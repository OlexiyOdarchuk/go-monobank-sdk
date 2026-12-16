// Package statement splits a statement range into windows the bank
// accepts and drains each one with [bank.DrainWindow]. The range
// helpers of personal and corporate share it, so both page the same
// way.
package statement

import (
	"context"
	"fmt"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// Range yields every transaction in [from, to], window by window,
// oldest window first. It returns cont=false when yield stopped the
// iteration, and the first error of a fetch, wrapped with the window
// it failed in.
func Range(ctx context.Context, from, to time.Time, fetch bank.StatementFetcher,
	yield func(bank.Transaction) bool) (cont bool, err error) {

	for cursor := from; !cursor.After(to); {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		end := cursor.Add(bank.MaxStatementWindow)
		if end.After(to) {
			end = to
		}
		cont, err := bank.DrainWindow(cursor, end, fetch, yield)
		if err != nil {
			return true, fmt.Errorf("range %s..%s: %w",
				cursor.Format(time.RFC3339), end.Format(time.RFC3339), err)
		}
		if !cont {
			return false, nil
		}
		// The API window is inclusive on both ends, so the next window
		// starts a second later; otherwise a row on the boundary would
		// come out twice.
		next := end.Add(time.Second)
		if !next.After(cursor) {
			return true, nil
		}
		cursor = next
	}

	return true, nil
}
