package business

import (
	"context"
	"fmt"
	"iter"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
)

// StatementAll lazily paginates operations within [from, to] on
// account, pulling pages via [Client.Statement] with pageSize. A pageSize
// of 0 or less, or above [StatementMaxLimit], is sent as
// StatementMaxLimit. If to is zero, the window ends at the moment each
// range over the iterator starts.
//
//	for op, err := range cli.StatementAll(ctx, "acc-1", from, time.Time{}, 0) {
//	    if err != nil { return err }
//	    process(op)
//	}
//
// The API takes the window in whole Unix seconds, so both bounds are
// truncated to the second and both are inclusive: from == to returns
// the operations of that second. A to before from (with a zero to, a from
// in the future) yields one error that matches [bank.ErrInvalidTimeRange],
// as [bank.DrainWindow] reports it, and [ErrInvalidTimeRange], and nothing
// is fetched. Otherwise [Client.Statement] rejects an account that has not the
// form of an IBAN with [ErrInvalidRequest] before sending a request.
//
// The spec does not say whether the bank includes the bounds it is sent.
// The iterator therefore asks for a second more on each side, so a request
// may be up to 2 s wider than the period, and drops the operations there;
// once a page shows that the lower bound is included, it sends that one as it
// is. With a zero to the upper bound is sent as it is, so as not to ask for a
// second in the future, unless a single second is left to read: a bank that
// leaves the bound out then returns the operations of the last second only
// to a later call.
//
// Order: the iterator asks for direction=DOWN, which the spec
// describes as "спочатку повертати старі операції" (oldest first), and
// relies on it: each page continues from the second of its newest
// operation. Operations of that second that come back on the next page
// are skipped if nothing in them changed. So is one that did change, such as a
// hold that closed with another amount, if its id, time, reverse flag, receipt,
// external reference and counterparty are the same: it comes once, with the
// amount and the status it had first. When it is not certain that it is the same
// operation, it comes twice rather than not at all: without an id, if one of
// those fields changed too, such as a receipt that came as the hold closed, or if
// the page has more operations with that id, time and flag than were yielded. A page whose times go down is not what the spec
// promises, and the iterator then yields an error wrapping
// [ErrStatementOrder] and stops rather than guess which operations it
// would miss. Operations are yielded oldest first.
//
// An operation without a time cannot be placed in the window: it ends the
// iterator with an error wrapping [monobank.ErrEmptyResponse]. One outside
// the period that was asked for ends it with [ErrStatementOrder]. Both
// errors name the row of the page, counting from 1, and no operation of
// that page is yielded. If the bank's answers have such operations, read the
// period with [Client.Statement], which returns them as they came.
//
// A full page whose operations all share one second shows neither the
// order nor what follows that second. The iterator then asks for the
// same window once more with the largest page the API allows
// ([StatementMaxLimit]), so a burst of up to that many operations in
// one second costs one extra request and nothing is lost.
//
// Same-second overflow: the endpoint has no offset, so when one second
// holds [StatementMaxLimit] operations or more, the rest of that second
// cannot be fetched. After yielding the operations it could fetch, the
// iterator yields a [*StatementOverflowError] (errors.Is
// [ErrStatementOverflow]) naming that second. A loop that stops on the
// error stops the iterator; a loop that goes on after it gets the rest
// of the window, starting at the next second.
func (c *Client) StatementAll(ctx context.Context, account string, from, to time.Time, pageSize int) iter.Seq2[StatementItem, error] {
	if pageSize <= 0 || pageSize > StatementMaxLimit {
		pageSize = StatementMaxLimit
	}

	return func(yield func(StatementItem, error) bool) {
		end := to
		if end.IsZero() {
			end = time.Now()
		}
		w := statementWalk{
			fetch: func(lo, hi int64, limit int) (StatementItems, error) {
				if err := nilctx.Err(ctx); err != nil {
					return nil, err
				}
				// A zero from reaches Statement as a negative second, which
				// it reports as ErrInvalidTimeRange.
				return c.Statement(ctx, account, time.Unix(lo, 0), time.Unix(hi, 0), StatementDown, limit)
			},
			pageSize: pageSize,
			lo:       from.Unix(),
			hi:       end.Unix(),
			openEnd:  to.IsZero(),
		}
		// The walk would end at once, which would read as an account
		// without operations.
		if w.hi < w.lo {
			_ = yield(StatementItem{}, fmt.Errorf("%w: %w: to (%d) is before from (%d)",
				bank.ErrInvalidTimeRange, ErrInvalidTimeRange, w.hi, w.lo))
			return
		}
		w.run(yield)
	}
}

// statementWalk is one range over [Client.StatementAll].
type statementWalk struct {
	// fetch returns the operations between two seconds, oldest first, at
	// most limit of them.
	fetch    func(lo, hi int64, limit int) (StatementItems, error)
	pageSize int
	// lo and hi are the window still to read, in whole seconds, both
	// inclusive.
	lo, hi int64
	// openEnd: hi is the current second, and the one after it is yet to come.
	openEnd bool
	// seen counts the operations already yielded at second lo.
	seen map[statementKey]int
	// fromIncluded: a page showed that the bank includes the lower bound.
	fromIncluded bool
	// ascending: a page showed that the bank answers oldest first.
	ascending bool
}

// statementKey tells apart the operations of a page.
type statementKey struct {
	item  StatementItem // without UltimateDebit, a pointer
	debit StatementUltimateDebit
}

// keyOf is the whole operation.
func keyOf(item StatementItem) statementKey {
	key := statementKey{item: item}
	if item.UltimateDebit != nil {
		key.debit = *item.UltimateDebit
	}
	key.item.UltimateDebit = nil

	return key
}

// stableOf has the fields of an operation that stay when a hold closes.
func stableOf(item StatementItem) StatementItem {
	return StatementItem{
		ID: item.ID, Time: item.Time, Reverse: item.Reverse,
		ReceiptID: item.ReceiptID, ExternalReference: item.ExternalReference,
		CounterEdrpou: item.CounterEdrpou, CounterIBAN: item.CounterIBAN, CounterName: item.CounterName,
	}
}

// sameID has the fields by which operations may be the same at all.
func sameID(item StatementItem) StatementItem {
	return StatementItem{ID: item.ID, Time: item.Time, Reverse: item.Reverse}
}

// given tells which operations of page were yielded before. Those equal as a
// whole are matched first. What is left of seen may have changed since, as a
// hold does that closes. If the page has more left with that id, time and
// reverse flag, one of them is new and it is not known which, since a hold can
// get a receipt or a counterparty as it closes: all are yielded. Otherwise they
// are matched by the fields that mostly stay, if they have an id. whole says that the page has every operation
// of the second where the last one was cut; without them the count proves
// nothing.
func (w *statementWalk) given(page StatementItems, whole bool) []bool {
	out := make([]bool, len(page))
	if len(w.seen) == 0 {
		return out
	}
	// Only the rows of the second where the last page was cut can be in seen.
	for i, item := range page {
		if item.Time.Unix() > w.lo {
			page = page[:i]
			break
		}
	}
	for i, item := range page {
		if key := keyOf(item); w.seen[key] > 0 {
			w.seen[key]--
			out[i] = true
		}
	}
	if !whole {
		return out
	}
	// What is left of the page less what is left of seen, by the id and by the
	// fields that stay.
	more, moreStable := make(map[StatementItem]int), make(map[StatementItem]int)
	for key, n := range w.seen {
		moreStable[stableOf(key.item)] -= n
		more[sameID(key.item)] -= n
	}
	for i, item := range page {
		if !out[i] {
			moreStable[stableOf(item)]++
			more[sameID(item)]++
		}
	}
	for i, item := range page {
		if !out[i] && !blank(item.ID) && more[sameID(item)] <= 0 && moreStable[stableOf(item)] == 0 {
			out[i] = true
		}
	}

	return out
}

func (w *statementWalk) run(yield func(StatementItem, error) bool) {
	limit := w.pageSize
	for w.lo <= w.hi {
		reqLo, reqHi := w.lo, w.hi+1
		if w.openEnd && w.lo < w.hi {
			reqHi = w.hi
		}
		// There is no second before 0.
		if !w.fromIncluded && w.lo != 0 {
			reqLo--
		}
		raw, err := w.fetch(reqLo, reqHi, limit)
		if err == nil {
			err = checkStatementPage(raw, reqLo, reqHi)
		}
		if err != nil {
			_ = yield(StatementItem{}, err)
			return
		}
		full := len(raw) >= limit
		page := raw
		for len(page) > 0 && page[0].Time.Unix() < w.lo {
			page = page[1:]
			w.fromIncluded = true
		}
		dropped := len(page) < len(raw)
		if len(page) == 0 {
			if full {
				// The second before the window filled the page. The next
				// request leaves it out: fromIncluded is now set.
				continue
			}
			return
		}
		first, last := page[0].Time.Unix(), page[len(page)-1].Time.Unix()
		w.ascending = w.ascending || raw[0].Time.Unix() < last
		if full && first == last {
			// Nothing is yielded from a page that a larger one, or one
			// without the second before the window, may start with.
			if limit < StatementMaxLimit {
				limit = StatementMaxLimit
				continue
			}
			if dropped {
				continue
			}
			if err := w.checkNothingBefore(last); err != nil {
				_ = yield(StatementItem{}, err)
				return
			}
		}

		given := w.given(page, !full || first != last)
		for i, item := range page {
			ts := item.Time.Unix()
			if ts > w.hi {
				break
			}
			if given[i] {
				continue
			}
			if !yield(item, nil) {
				return
			}
		}
		if !full || last > w.hi {
			// The page reached the end of the window.
			return
		}
		limit = w.pageSize
		w.seen = make(map[statementKey]int)
		if first == last {
			// A full page of the largest size, all in one second.
			if !yield(StatementItem{}, &StatementOverflowError{Second: time.Unix(last, 0)}) {
				return
			}
			w.lo = last + 1
			continue
		}
		// last > lo here, since first >= lo.
		w.lo = last
		for _, item := range page {
			if item.Time.Unix() == last {
				w.seen[keyOf(item)]++
			}
		}
	}
}

// checkNothingBefore is called for a page of the largest size that lies in
// one second. If the bank answers oldest first, the window has no operation
// before that second. If it does not, they are hidden, and only a request
// that ends before the second shows them. The upper bound may or may not be
// included, so both ways are tried. A page that already showed the order
// makes this unnecessary.
func (w *statementWalk) checkNothingBefore(second int64) error {
	if w.ascending || second == w.lo {
		return nil
	}
	reqLo := max(w.lo-1, 0)
	for _, reqHi := range []int64{second - 1, second} {
		if reqHi <= reqLo {
			continue
		}
		page, err := w.fetch(reqLo, reqHi, StatementMaxLimit)
		if err != nil {
			return err
		}
		for _, item := range page {
			if ts := item.Time.Unix(); ts >= w.lo && ts < second {
				return statementPageError(fmt.Sprintf(
					"a full page at %d hid the operations before it", second))
			}
		}
	}

	return nil
}

// statementPageError reports a page the iterator cannot page by. It wraps
// [ErrStatementOrder] but gives its own message, since not every such page
// is out of order.
type statementPageError string

func (e statementPageError) Error() string { return "business: statement: " + string(e) }

func (statementPageError) Unwrap() error { return ErrStatementOrder }

// checkStatementPage checks that every operation of page has a time in
// [lo, hi] and that the times never go down.
func checkStatementPage(page StatementItems, lo, hi int64) error {
	for i := range page {
		if page[i].Time.IsZero() {
			return noFieldError(inRow("time", i))
		}
		if ts := page[i].Time.Unix(); ts < lo || ts > hi {
			return statementPageError(fmt.Sprintf("the operation in row %d is outside the period %d to %d that was asked for",
				i+1, lo, hi))
		}
		if i > 0 && page[i].Time.Before(page[i-1].Time.Time) {
			return fmt.Errorf("%w: operation %d is at %d, after one at %d",
				ErrStatementOrder, i, page[i].Time.Unix(), page[i-1].Time.Unix())
		}
	}

	return nil
}
