package bank

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

// StatementMaxRows is the maximum number of transactions a single
// /personal/statement response contains. Both personal and corporate
// specs say a full page may leave older rows out. Request the next
// page with to set to the oldest timestamp returned and leave out the
// rows of that second you already have. The corporate spec warns that row order is
// unspecified, so [DrainWindow] finds the oldest timestamp by value.
const StatementMaxRows = 500

// ErrStatementOverflow is matched by [errors.Is] when a statement
// window holds [StatementMaxRows] or more transactions in one second.
// The error is a [*StatementOverflowError].
var ErrStatementOverflow = errors.New("bank: statement has too many transactions in one second")

// ErrInvalidTimeRange is matched by [errors.Is] when to precedes from
// in [DrainWindow] or the range helpers of personal and corporate, and when
// from is the zero time there or in Transactions. The
// range helpers also reject a start more than an hour in the future, and
// Transactions of personal a period the spec does not allow in one call.
// Nothing is fetched.
var ErrInvalidTimeRange = errors.New("bank: invalid statement time range")

// ErrStatementRowsUnreadable is matched by [errors.Is] when a statement of
// personal or corporate has rows with an amount or a currency code that is
// there but cannot be read. Such a row is not given, because it would look
// like one of 0; the text names its time and the field. All the other rows
// come with the error: the range helpers read the rest of the range and give
// this error at the end. An error that matches only this one leaves nothing
// else out.
var ErrStatementRowsUnreadable = errors.New("bank: some rows of the statement cannot be read")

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
// taken in whole Unix seconds. An earlier to and a from not after 1970-01-01 UTC
// (an unset one) return [ErrInvalidTimeRange]
// without calling fetch or yield. The window must fit one request (see [MaxStatementWindow]).
//
// The bank keeps the newest rows of a window when it cuts a response,
// in an order it does not promise. So DrainWindow takes the oldest row
// of a page by its time, not by its position. Rows newer than the to of
// the request are dropped first: a server that ignores to sends them.
// A page is full when StatementMaxRows rows or more are left and none
// of them is older than from; then rows may remain at or before the
// oldest second of the page, and DrainWindow fetches [from, that second]
// again. Of that boundary second it then skips one row for each row it
// has passed on: an equal one, else one with the same id and amount, else
// one with the same id and an amount of the same sign, since a hold can
// settle between two requests, at another amount too. So a payment and its
// reversal under one id are two rows, in whatever order they come. Rows at
// other seconds are not compared. Each full page moves the upper bound at
// least one second earlier, so the loop ends.
//
// Such a row can come twice, before and after it settled, when nothing tells
// it for sure: when it has no id, because rows without one are compared as a
// whole, and when its amount changed and other new rows of the second have
// the same id and sign. A row twice is better than one lost.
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
	if from.Unix() <= 0 {
		return true, fmt.Errorf("%w: from (%s) is not after 1970-01-01 UTC, so it looks unset; no account has rows that old", ErrInvalidTimeRange, from.UTC().Format(time.DateOnly))
	}
	lo, hi := from.Unix(), to.Unix()
	if hi < lo {
		return true, fmt.Errorf("%w: to (%d) is before from (%d)", ErrInvalidTimeRange, hi, lo)
	}
	// given holds the rows already passed on at second hi, once hi has
	// been moved to the oldest second of a full page. Rows newer than
	// hi are outside the next request, and rows older than hi have not
	// been seen, so only that one second needs remembering.
	var given Transactions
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
				return true, jsonfield.Unusable(fmt.Errorf("bank: row %d of %d of the statement page for %d..%d has no time, so the rest of the window cannot be paged without losing rows",
					i+1, len(page), reqFrom, hi))
			}
		}
		sent := len(page)
		// Before the page is counted: rows newer than hi say nothing
		// about how much of the window is left.
		page = slices.DeleteFunc(page, func(t Transaction) bool { return t.Time.Unix() > hi })
		slices.SortStableFunc(page, func(a, b Transaction) int {
			return cmp.Compare(b.Time.Unix(), a.Time.Unix())
		})

		again := repeats(page, given)
		for i := range page {
			if again[i] || page[i].Time.Unix() < lo {
				continue
			}
			if !yield(page[i]) {
				return false, nil
			}
		}

		if len(page) < StatementMaxRows {
			if sent == StatementMaxRows && len(page) < sent {
				return true, jsonfield.Unusable(fmt.Errorf("bank: the server ignored to (%d) and sent %d transactions, the most a response holds; older transactions of the window may be missing", hi, sent))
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

		given = slices.DeleteFunc(page, func(t Transaction) bool { return t.Time.Unix() != oldest })
		hi = oldest
	}
}

// repeats marks the rows of page that are among given, the rows of its
// newest second that an earlier page had. Each given row accounts for one
// row of page: an equal one if there is any, else one with its [rowKey], else
// one with its [signKey] if there are no more of those than given rows left
// to account for. The bank calls the id unique, but going by it alone would
// lose a row if it were not, and drop the wrong one when the second comes in
// another order.
func repeats(page, given Transactions) []bool {
	marked := make([]bool, len(page))
	if len(given) == 0 {
		return marked
	}
	second := given[0].Time.Unix()
	equal, sameKey := make(map[Transaction]int), make(map[rowKey]int)
	for i := range given {
		equal[given[i]]++
		sameKey[keyOf(&given[i])]++
	}
	for i := range page {
		if equal[page[i]] > 0 {
			equal[page[i]]--
			sameKey[keyOf(&page[i])]--
			marked[i] = true
		}
	}
	for i := range page {
		key := keyOf(&page[i])
		if !marked[i] && key.id != "" && page[i].Time.Unix() == second && sameKey[key] > 0 {
			sameKey[key]--
			marked[i] = true
		}
	}

	left, found := make(map[signKey]int), make(map[signKey]int)
	for key, n := range sameKey {
		left[key.sign()] += n
	}
	for i := range page {
		if !marked[i] && page[i].Time.Unix() == second {
			found[keyOf(&page[i]).sign()]++
		}
	}
	for i := range page {
		key := keyOf(&page[i]).sign()
		if !marked[i] && key.id != "" && page[i].Time.Unix() == second && found[key] <= left[key] {
			marked[i] = true
		}
	}

	return marked
}

// rowKey tells the rows of one second apart when a row may have changed
// since the last page. A row has no mark of a reversal but the sign of its
// amount. An empty id says nothing, so such rows are only compared whole.
type rowKey struct {
	id     string
	amount int64
}

func keyOf(t *Transaction) rowKey { return rowKey{t.ID, t.Amount.Minor} }

// signKey is a [rowKey] whose amount may have changed too, but not between a
// debit and a credit.
type signKey struct {
	id   string
	sign int
}

func (k rowKey) sign() signKey { return signKey{k.id, cmp.Compare(k.amount, 0)} }
