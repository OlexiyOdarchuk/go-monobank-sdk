package business

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"time"

	"github.com/vtopc/epoch"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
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
// the page has more operations with that id, time and flag than were yielded. A
// page whose times go down is not what the spec promises, and the iterator then
// yields an error wrapping [ErrStatementOrder] and stops rather than guess
// which operations it would miss. Operations are yielded oldest first. A
// reversal is never taken for a repeat of the operation it reverses. For the
// ones that were pending read their period again later, see [StatementItem].
//
// An operation that cannot be read, or has no amount or no time, gives a
// [monobank.RowError], and the iterator goes on. The error comes in the place of
// the operation, or before the others of its page if its time cannot be read or
// does not fit between theirs; near the second where two pages meet such a one
// may be reported twice. A loop that stops there, as the one above, can start
// again from the last operation it got and has not passed over one. When such
// operations fill a full page, alone or with those of one second, an error
// wrapping [ErrStatementOrder] ends the iterator after their errors. So does an
// operation outside the period that was asked for: then nothing of the page is
// yielded.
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
			fetch: func(lo, hi int64, limit int) (*statementPage, error) {
				if err := nilctx.Err(ctx); err != nil {
					return nil, err
				}
				// A zero from reaches Statement as a negative second, which
				// it reports as ErrInvalidTimeRange.
				return c.statementPage(ctx, account, time.Unix(lo, 0), time.Unix(hi, 0), StatementDown, limit)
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
	fetch    func(lo, hi int64, limit int) (*statementPage, error)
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
// are matched by the fields that mostly stay, if they have an id. whole says
// that the page has every operation of the second where the last one was cut;
// without them the count proves nothing.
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
		answer, err := w.fetch(reqLo, reqHi, limit)
		var raw StatementItems
		var lost []*monobank.RowError
		var bad map[string][]*monobank.RowError
		var open bool
		if err == nil {
			raw, lost, bad, open = answer.placed(reqLo, reqHi)
			err = checkStatementPage(raw, reqLo, reqHi)
		}
		if err != nil {
			_ = yield(StatementItem{}, err)
			return
		}
		full := answer.came >= limit
		if full && len(raw) == 0 && limit < StatementMaxLimit {
			limit = StatementMaxLimit
			continue
		}
		page := raw
		for len(page) > 0 && page[0].Time.Unix() < w.lo {
			page = page[1:]
			w.fromIncluded = true
		}
		dropped := len(page) < len(raw)
		if len(page) == 0 {
			if full && dropped {
				// The second before the window filled the page. The next
				// request leaves it out: fromIncluded is now set.
				continue
			}
			if yieldLost(lost, yield) && full {
				_ = yield(StatementItem{}, statementPageError("no operation of a full page has a place in it, so the rest cannot be read"))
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
				if yieldLost(lost, yield) {
					_ = yield(StatementItem{}, err)
				}
				return
			}
		}

		// Those without a place, before the operations of the page: who stops at
		// an error has not passed over one, wherever it belongs.
		if !yieldLost(lost, yield) {
			return
		}
		given := w.given(page, !full || first != last)
		for i, item := range page {
			ts := item.Time.Unix()
			if ts > w.hi {
				break
			}
			if rows := bad[item.ID]; len(rows) > 0 {
				bad[item.ID] = rows[1:]
				if !given[i] && !yield(StatementItem{}, rows[0]) {
					return
				}

				continue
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
		if first == last && open {
			// Whether this second holds more, or a later one is on the page
			// already, nothing tells.
			_ = yield(StatementItem{}, statementPageError(fmt.Sprintf(
				"%d operations of a full page have no usable time, so the rest cannot be read", len(lost))))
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

// yieldLost reports whether the caller goes on after the errors.
func yieldLost(lost []*monobank.RowError, yield func(StatementItem, error) bool) bool {
	for _, row := range lost {
		if !yield(StatementItem{}, row) {
			return false
		}
	}

	return true
}

// standInMark starts the ID of a stand-in. No decoded text has it: it is not
// UTF-8, and encoding/json replaces such bytes.
const standInMark = "\xff"

// placed returns the operations of the page that have a place in it, and the
// errors for the rest: those without a time. An operation that cannot be read
// has a place if its time can, lies in the request reqLo..reqHi and does not go
// back between those around it. A stand-in with that time takes it, so that the
// walk moves over it as over any other; its ID, made of the text of the row, has
// the errors in bad. open says that one of the rest came before the first
// operation with a place or after the last one: one between two of a second is of
// that second too.
func (p *statementPage) placed(reqLo, reqHi int64) (
	page StatementItems, lost []*monobank.RowError, bad map[string][]*monobank.RowError, open bool,
) {
	rowError := func(l rowerr.Lost) *monobank.RowError { return rowerr.Of(lostRows("", []rowerr.Lost{l}))[0] }
	page = make(StatementItems, 0, p.came)
	bad = map[string][]*monobank.RowError{}
	next, before := 0, reqLo // the operation to come, and the time of the one before
	for i, left := 0, p.lost; i < p.came; i++ {
		if len(left) == 0 || left[0].Index != i {
			item := p.items[next]
			if next++; item.Time.IsZero() {
				lost = append(lost, rowError(rowerr.Lost{Index: i, Field: "time", Missing: true}))

				continue
			}
			before = item.Time.Unix()
			page = append(page, item)

			continue
		}
		l := left[0]
		left = left[1:]
		var row struct {
			Time *epoch.Seconds `json:"time"`
		}
		if lenient.Fill(l.Raw, &row); row.Time == nil || row.Time.IsZero() {
			lost = append(lost, rowError(l))

			continue
		}
		after := reqHi
		for _, item := range p.items[next:] {
			if !item.Time.IsZero() {
				after = min(after, item.Time.Unix())

				break
			}
		}
		if at := row.Time.Unix(); at < before || at > after {
			lost = append(lost, rowError(l))

			continue
		}
		before = row.Time.Unix()
		id := standInMark + string(l.Raw)
		bad[id] = append(bad[id], rowError(l))
		page = append(page, StatementItem{ID: id, Time: *row.Time})
	}

	open = len(lost) > 0 && (lost[0].Index == 0 || lost[len(lost)-1].Index == p.came-1)

	return page, lost, bad, open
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
		items, lost, _, _ := page.placed(reqLo, reqHi)
		if slices.ContainsFunc(items, func(item StatementItem) bool {
			ts := item.Time.Unix()

			return ts >= w.lo && ts < second
		}) {
			return statementPageError(fmt.Sprintf(
				"a full page at %d hid the operations before it", second))
		}
		if len(lost) > 0 {
			return statementPageError(fmt.Sprintf(
				"a full page at %d may have hidden operations before it: %d without a usable time came", second, len(lost)))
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

// checkStatementPage checks that the time of every operation of page is in
// [lo, hi] and that the times never go down. The operations without a place are
// not in page, so an error counts only the others, from 0.
func checkStatementPage(page StatementItems, lo, hi int64) error {
	for i := range page {
		if ts := page[i].Time.Unix(); ts < lo || ts > hi {
			return statementPageError(fmt.Sprintf("operation %d is outside the period %d to %d that was asked for", i, lo, hi))
		}
		if i > 0 && page[i].Time.Before(page[i-1].Time.Time) {
			return fmt.Errorf("%w: operation %d is at %d, after one at %d",
				ErrStatementOrder, i, page[i].Time.Unix(), page[i-1].Time.Unix())
		}
	}

	return nil
}
