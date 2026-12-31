// Package statement splits a statement range into windows the bank
// accepts and drains each one with [bank.DrainWindow]. The range
// helpers of personal and corporate share it, so both page the same
// way.
package statement

import (
	"context"
	"errors"
	"fmt"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// futureSlack is how far past the caller's clock the walk may start, so
// that a clock up to an hour behind the bank's does not hide the newest
// rows. One further behind does, without an error.
const futureSlack = int64(time.Hour / time.Second)

// Range yields every transaction in [from, to], newest first: it walks
// the windows from to backwards, and [bank.DrainWindow] gives the rows of
// each one newest first. So when it stops early, every row newer than the
// last one passed on has been passed on too, and the walk can go on from
// that row's second.
//
// Both bounds are taken in whole Unix seconds, as the API counts them,
// and both are inclusive, so to equal to from covers that one second. A
// to before from is [bank.ErrInvalidTimeRange], and nothing is fetched.
//
// now is the caller's clock. A to more than an hour past it is cut to
// that hour: the walk starts at to, and the bank answers a window that
// starts in the future with 400, while with a working clock no row can be
// that new. A from
// past that hour leaves nothing to ask for and is
// [bank.ErrInvalidTimeRange] too.
//
// A from that [CheckFrom] refuses is [bank.ErrInvalidTimeRange]: the walk down
// to it would end with an error after hundreds of requests.
//
// It returns cont=false when yield stopped the iteration, and the
// first error of a fetch, wrapped with the window it failed in.
//
// For a row that cannot be read yield gets a [monobank.RowError], in the place
// that the time of the row gives it, or before the other rows of its page if
// that time cannot be read or is outside the window; the walk goes on. So a
// caller who stops at any error has not passed over a row. Such a row without a
// time can come on two pages, and is then reported twice. When the range takes
// more than one request, the text names the window of the row's page. A full
// page without any time ends the walk, as nothing tells what is left of the
// window.
func Range(ctx context.Context, from, to, now time.Time, fetch PageFetcher,
	yield func(bank.Transaction, error) bool) (cont bool, err error) {

	// The errors for the stand-ins of the last page, by their ID.
	var lost map[string][]*monobank.RowError
	whole := windowText(from, to)

	return walk(ctx, from, to, now, func(from, to time.Time) (bank.Transactions, error) {
		page, err := fetch(from, to)
		if err != nil {
			return nil, err
		}
		standIns, timed := page.standIns(from, to)
		if n := len(standIns); n >= bank.StatementMaxRows && len(page.Rows) == 0 && timed == 0 {
			return nil, jsonfield.Unusable(fmt.Errorf("bank: a full page of %d rows has no time that can be read, so the rest of the statement cannot be paged", n))
		}
		// The numbers count anew in each page, so with several the text says in
		// which.
		in := windowText(from, to)
		if in == whole {
			in = ""
		}
		lost = make(map[string][]*monobank.RowError, len(standIns))
		for i, row := range rowerr.Of(page.lostIn(in)) {
			id := standIns[i].ID
			lost[id] = append(lost[id], row)
		}

		return append(standIns, page.Rows...), nil
	}, func(tx bank.Transaction) bool {
		if rows := lost[tx.ID]; len(rows) > 0 {
			lost[tx.ID] = rows[1:]

			return yield(bank.Transaction{}, rows[0])
		}

		return yield(tx, nil)
	})
}

// windowText is the text of a window for an error.
func windowText(from, to time.Time) string {
	return time.Unix(from.Unix(), 0).Format(time.RFC3339) + ".." + time.Unix(to.Unix(), 0).Format(time.RFC3339)
}

// PageFetcher fetches a single window [from, to], as a [bank.StatementFetcher].
type PageFetcher func(from, to time.Time) (*Page, error)

// All collects what [Range] gives: the rows, and the error for those that
// cannot be read together with the one that ended the walk, if there is one.
func All(ctx context.Context, from, to, now time.Time, fetch PageFetcher) (bank.Transactions, error) {
	var all bank.Transactions
	var lost []*monobank.RowError
	_, err := Range(ctx, from, to, now, fetch, func(tx bank.Transaction, err error) bool {
		if row, ok := errors.AsType[*monobank.RowError](err); ok {
			lost = append(lost, row)
		} else {
			all = append(all, tx)
		}

		return true
	})

	return all, rowerr.End(rowerr.Join(lost, lostPrefix), err)
}

// CheckFrom refuses a from that is not later than 1970-01-01 UTC, in the whole
// seconds that are sent: it is the zero time or a Unix time that was not set.
func CheckFrom(from time.Time) error {
	if from.Unix() <= 0 {
		return fmt.Errorf("%w: from (%s) is not after 1970-01-01 UTC, so it looks unset; no account has rows that old", bank.ErrInvalidTimeRange, from.UTC().Format(time.DateOnly))
	}

	return nil
}

func walk(ctx context.Context, from, to, now time.Time, fetch bank.StatementFetcher,
	yield func(bank.Transaction) bool) (cont bool, err error) {

	if err := CheckFrom(from); err != nil {
		return true, err
	}
	lo, hi := from.Unix(), to.Unix()
	if hi < lo {
		return true, fmt.Errorf("%w: to (%d) is before from (%d)", bank.ErrInvalidTimeRange, hi, lo)
	}
	hi = min(hi, now.Unix()+futureSlack)
	if hi < lo {
		return true, fmt.Errorf("%w: from (%d) is in the future", bank.ErrInvalidTimeRange, lo)
	}
	width := int64(bank.MaxStatementWindow / time.Second)
	for end := hi; ; {
		if err := nilctx.Err(ctx); err != nil {
			return true, err
		}
		start := lo
		if end-lo > width {
			start = end - width
			// A last window of one second would cost a request of its
			// own, borrowing a second ([bank.DrainWindow] cannot send
			// from == to, which the bank answers with 400). Starting
			// this window a second later leaves the last one two
			// seconds wide and keeps every window within 31 days.
			if start-1 == lo {
				start++
			}
		}
		wFrom, wTo := time.Unix(start, 0), time.Unix(end, 0)
		cont, err := bank.DrainWindow(wFrom, wTo, fetch, yield)
		if err != nil {
			return true, fmt.Errorf("range %s: %w", windowText(wFrom, wTo), err)
		}
		if !cont {
			return false, nil
		}
		if start == lo {
			return true, nil
		}
		// The API window is inclusive on both ends, so the next window
		// ends a second earlier; otherwise a row on the boundary would
		// come out twice.
		end = start - 1
	}
}
