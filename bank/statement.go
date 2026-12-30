package bank

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"
)

// StatementMaxRows is the maximum number of transactions a single
// /personal/statement response contains. Both personal and corporate
// specs say a full page may leave older rows out. Request the next
// page with to set to the oldest timestamp returned and deduplicate
// by transaction ID. The corporate spec warns that row order is
// unspecified, so [DrainWindow] finds the oldest timestamp by value.
const StatementMaxRows = 500

// ErrStatementOverflow is matched by [errors.Is] when a statement
// window holds [StatementMaxRows] or more transactions in one second.
// The error is a [*StatementOverflowError].
var ErrStatementOverflow = errors.New("bank: statement has too many transactions in one second")

// ErrInvalidTimeRange is matched by [errors.Is] when to precedes from
// in [DrainWindow] or the range helpers of personal and corporate. The
// range helpers also reject a start more than an hour in the future.
// Nothing is fetched.
var ErrInvalidTimeRange = errors.New("bank: invalid statement time range")

// StatementOverflowError reports a second that holds
// [StatementMaxRows] or more transactions. The API pages only by time,
// so the rows of that second past the cap cannot be fetched, and a
// complete statement of a range that includes Second cannot be had.
// The rows newer than Second, and those of Second that fitted a response,
// were passed on before the error. The older ones were not fetched: get
// them with a new call whose to is Second minus one second (with personal,
// wait 60 s before it). When Second is from, the range has nothing older,
// and that call would return [ErrInvalidTimeRange].
type StatementOverflowError struct {
	// Second is the second that overflowed, in whole seconds.
	Second time.Time
}

func (e *StatementOverflowError) Error() string {
	return fmt.Sprintf("bank: %d or more transactions at %s (%d); the statement cannot page within one second",
		StatementMaxRows, e.Second.UTC().Format(time.RFC3339), e.Second.Unix())
}

// Is makes [errors.Is] match [ErrStatementOverflow].
func (e *StatementOverflowError) Is(target error) bool { return target == ErrStatementOverflow }

// StatementFetcher fetches a single statement window [from, to]
// (inclusive). It is the per-client closure [DrainWindow] calls one or
// more times to work around the [StatementMaxRows] cap. [DrainWindow]
// passes whole seconds and never from equal to to.
type StatementFetcher func(from, to time.Time) (Transactions, error)

// DrainWindow yields every transaction in [from, to], working around
// the [StatementMaxRows]-per-response cap. Both bounds are inclusive and
// taken in whole Unix seconds. An earlier to returns [ErrInvalidTimeRange]
// without calling fetch or yield. The window must fit one request (see [MaxStatementWindow]).
//
// The bank keeps the newest rows of a window when it cuts a response,
// in an order it does not promise. So DrainWindow takes the oldest row
// of a page by its time, not by its position. Rows newer than the to of
// the request are dropped first: a server that ignores to sends them.
// A page is full when StatementMaxRows rows or more are left and none
// of them is older than from; then rows may remain at or before the
// oldest second of the page, and DrainWindow fetches [from, that second]
// again. Rows of that boundary second that were already passed on are
// skipped by id; rows at other seconds are not compared. Each full page
// moves the upper bound at least one second earlier, so the loop ends.
//
// A request with from equal to to is answered with 400 ("Value 'to'
// must be greater than 'from'"), so a one-second window is fetched as
// [from-1s, from]. Rows outside [from, to] are skipped.
//
// Each transaction is passed to yield once, newest-first; yield reports
// whether to continue (the [iter.Seq] convention). DrainWindow returns
// cont=false when yield stopped iteration early. It returns the error
// of a failed fetch, or a [*StatementOverflowError] when a page holds
// StatementMaxRows rows of one second: the rows past the cap cannot be
// fetched, and stopping with an error is better than losing them
// without one. For the same reason it returns an error when a response
// has exactly StatementMaxRows rows and some are newer than to: the
// server ignored to, and the cap may have cut the window. A row without
// a time (a missing or null "time", which decodes as the zero time) is
// an error for the same reason: its place in the window is unknown. The
// rows of earlier pages were passed on before it.
func DrainWindow(from, to time.Time, fetch StatementFetcher, yield func(Transaction) bool) (cont bool, err error) {
	lo, hi := from.Unix(), to.Unix()
	if hi < lo {
		return true, fmt.Errorf("%w: to (%d) is before from (%d)", ErrInvalidTimeRange, hi, lo)
	}
	// seen holds the ids already passed on at second hi, once hi has
	// been moved to the oldest second of a full page. Rows newer than
	// hi are outside the next request, and rows older than hi have not
	// been seen, so only that one second needs remembering.
	var seen map[string]struct{}
	for {
		reqFrom := lo
		if reqFrom == hi {
			reqFrom = lo - 1
		}
		page, err := fetch(time.Unix(reqFrom, 0), time.Unix(hi, 0))
		if err != nil {
			return true, err
		}
		// A copy, so the fetcher's slice is not modified.
		page = slices.Clone(page)
		// A row without a time, absent or null on the wire, cannot be
		// placed in the window: it would be skipped as older than from,
		// and as the oldest row of a full page it would end the loop with
		// rows of the window still unread. Before any row of this page is
		// passed on; the text names the row, not what it holds.
		for i := range page {
			if page[i].Time.IsZero() {
				return true, fmt.Errorf("bank: row %d of %d of the statement page for %d..%d has no time, so the rest of the window cannot be paged without losing rows",
					i+1, len(page), reqFrom, hi)
			}
		}
		sent := len(page)
		// Before the page is counted: rows newer than hi say nothing
		// about how much of the window is left.
		page = slices.DeleteFunc(page, func(t Transaction) bool { return t.Time.Unix() > hi })
		slices.SortStableFunc(page, func(a, b Transaction) int {
			return cmp.Compare(b.Time.Unix(), a.Time.Unix())
		})

		for i := range page {
			s := page[i].Time.Unix()
			if s < lo {
				continue
			}
			if s == hi {
				if _, dup := seen[page[i].ID]; dup {
					continue
				}
			}
			if !yield(page[i]) {
				return false, nil
			}
		}

		if len(page) < StatementMaxRows {
			if sent == StatementMaxRows && len(page) < sent {
				return true, fmt.Errorf("bank: the server ignored to (%d) and sent %d transactions, the most a response holds; older transactions of the window may be missing", hi, sent)
			}

			return true, nil
		}
		oldest := page[len(page)-1].Time.Unix()
		if oldest < lo {
			// The page reaches below the window, so all of the window
			// fitted in it.
			return true, nil
		}
		if page[0].Time.Unix() == oldest {
			// A full page within one second: the rest of that second
			// cannot be paged to. Any other full page has oldest < hi,
			// so the next request moves.
			return true, &StatementOverflowError{Second: time.Unix(oldest, 0)}
		}

		seen = make(map[string]struct{})
		for i := range page {
			if page[i].Time.Unix() == oldest {
				seen[page[i].ID] = struct{}{}
			}
		}
		hi = oldest
	}
}
