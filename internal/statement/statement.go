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
// oldest window first. Both bounds are taken in whole Unix seconds, as
// the API counts them, and both are inclusive, so to equal to from
// covers that one second. A to before from yields nothing and fetches
// nothing.
//
// It returns cont=false when yield stopped the iteration, and the
// first error of a fetch, wrapped with the window it failed in.
func Range(ctx context.Context, from, to time.Time, fetch bank.StatementFetcher,
	yield func(bank.Transaction) bool) (cont bool, err error) {

	lo, hi := from.Unix(), to.Unix()
	if hi < lo {
		return true, nil
	}
	width := int64(bank.MaxStatementWindow / time.Second)
	for cursor := lo; ; {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		end := hi
		if hi-cursor > width {
			end = cursor + width
			// A last window of one second would cost a request of its
			// own, borrowing a second ([bank.DrainWindow] cannot send
			// from == to, which the bank answers with 400). Ending
			// this window a second earlier leaves the last one two
			// seconds wide and keeps every window within 31 days.
			if end+1 == hi {
				end--
			}
		}
		wFrom, wTo := time.Unix(cursor, 0), time.Unix(end, 0)
		cont, err := bank.DrainWindow(wFrom, wTo, fetch, yield)
		if err != nil {
			return true, fmt.Errorf("range %s..%s: %w",
				wFrom.Format(time.RFC3339), wTo.Format(time.RFC3339), err)
		}
		if !cont {
			return false, nil
		}
		if end == hi {
			return true, nil
		}
		// The API window is inclusive on both ends, so the next window
		// starts a second later; otherwise a row on the boundary would
		// come out twice.
		cursor = end + 1
	}
}
