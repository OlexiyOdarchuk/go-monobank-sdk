package business

import (
	"context"
	"fmt"
	"iter"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// ContactsAll returns an iter.Seq2 iterator over every payroll
// contact in the company. Pages are pulled lazily one by one via
// [Client.Contacts] with step pageSize (0 → API default). The spec
// allows at most 500: a larger pageSize is sent as 500 on every page,
// where [Client.Contacts] refuses it. If ctx is canceled or one of the
// calls returns an error, the iterator yields (Contact{}, err) and stops.
//
//	for c, err := range cli.ContactsAll(ctx, 0) {
//	    if err != nil { return err }
//	    process(c)
//	}
//
// To stop early, use an ordinary break.
func (c *Client) ContactsAll(ctx context.Context, pageSize int) iter.Seq2[Contact, error] {
	pageSize = min(pageSize, maxContactsLimit)

	return func(yield func(Contact, error) bool) {
		offset := 0
		for {
			if err := ctx.Err(); err != nil {
				_ = yield(Contact{}, err)
				return
			}
			page, err := c.Contacts(ctx, pageSize, offset)
			if err != nil {
				_ = yield(Contact{}, err)
				return
			}
			for _, contact := range page.Contacts {
				if !yield(contact, nil) {
					return
				}
			}
			if !page.HasMore || len(page.Contacts) == 0 {
				return
			}
			offset += len(page.Contacts)
		}
	}
}

// StatementAll lazily paginates operations within [from, to] on
// account, pulling pages via [Client.Statement] with pageSize (0 → API
// default). A pageSize above [StatementMaxLimit] is sent as
// StatementMaxLimit: a bank that caps the page there would otherwise
// seem to have sent the last page. If to is zero, the window ends at
// the moment each range over the iterator starts.
//
//	for op, err := range cli.StatementAll(ctx, "acc-1", from, time.Time{}, 500) {
//	    if err != nil { return err }
//	    process(op)
//	}
//
// The API takes the window in whole Unix seconds, so both bounds are
// truncated to the second and both are inclusive: from == to returns
// the operations of that second. A to before from (with a zero to, a from
// in the future) yields one error that matches [bank.ErrInvalidTimeRange],
// as [bank.DrainWindow] reports it, and [ErrInvalidTimeRange], and nothing
// is fetched. Otherwise [Client.Statement] rejects an empty or blank account
// with [ErrInvalidRequest] before sending a request.
//
// Order: the iterator asks for direction=DOWN, which the spec
// describes as "спочатку повертати старі операції" (oldest first), and
// relies on it: each page continues from the second of its newest
// operation. Operations of that second that come back on the next page
// are skipped by ID. A page whose times go down is not what the spec
// promises, and the iterator then yields an error wrapping
// [ErrStatementOrder] and stops rather than guess which operations it
// would miss. Operations are yielded oldest first.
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
	return func(yield func(StatementItem, error) bool) {
		end := to
		if end.IsZero() {
			end = time.Now()
		}
		// lo and hi are the window still to read, in whole seconds,
		// both inclusive.
		lo, hi := from.Unix(), end.Unix()
		// The loop below would end at once, which would read as an
		// account without operations.
		if hi < lo {
			_ = yield(StatementItem{}, fmt.Errorf("%w: %w: to (%d) is before from (%d)",
				bank.ErrInvalidTimeRange, ErrInvalidTimeRange, hi, lo))
			return
		}
		// seen holds the IDs already yielded at second lo.
		seen := make(map[string]struct{})
		maxed := false // the next request asks for StatementMaxLimit rows
		for lo <= hi {
			if err := ctx.Err(); err != nil {
				_ = yield(StatementItem{}, err)
				return
			}
			limit := min(pageSize, StatementMaxLimit)
			if maxed {
				limit = StatementMaxLimit
			}
			maxed = false
			// The API refuses from == to. A one-second window is asked
			// for as [lo, lo+1]: rows of lo come first, and rows past hi
			// are dropped below.
			reqHi := max(hi, lo+1)
			// A zero from reaches Statement as a negative second, which
			// it reports as ErrInvalidTimeRange.
			raw, err := c.Statement(ctx, account, time.Unix(lo, 0), time.Unix(reqHi, 0), StatementDown, limit)
			if err != nil {
				_ = yield(StatementItem{}, err)
				return
			}
			if err := checkOldestFirst(raw); err != nil {
				_ = yield(StatementItem{}, err)
				return
			}
			// limit <= 0 is the API default, whose size the iterator
			// does not rely on: any such page may be full.
			full := len(raw) > 0 && (limit <= 0 || len(raw) >= limit)
			// Rows before lo are outside the window the iterator asked
			// for; dropping them keeps every step moving forward.
			page := raw
			for len(page) > 0 && page[0].Time.Unix() < lo {
				page = page[1:]
			}
			if len(page) == 0 {
				if full {
					_ = yield(StatementItem{}, fmt.Errorf("%w: a full page for [%d, %d] holds no operation in it",
						ErrStatementOrder, lo, reqHi))
				}
				return
			}
			first, last := page[0].Time.Unix(), page[len(page)-1].Time.Unix()
			if full && first == last && limit < StatementMaxLimit {
				// Nothing is yielded from this page: the larger one
				// starts with the same rows.
				maxed = true

				continue
			}

			for _, item := range page {
				ts := item.Time.Unix()
				if ts > hi {
					break
				}
				if _, dup := seen[item.ID]; dup && ts == lo {
					continue
				}
				if !yield(item, nil) {
					return
				}
			}
			if !full || last > hi {
				// The page reached the end of the window.
				return
			}
			if first == last {
				// A full page of the largest size, all in one second.
				if !yield(StatementItem{}, &StatementOverflowError{Second: time.Unix(last, 0)}) {
					return
				}
				lo = last + 1
				clear(seen)
				continue
			}
			// last > lo here, since first >= lo.
			lo = last
			clear(seen)
			for _, item := range page {
				if item.Time.Unix() == lo {
					seen[item.ID] = struct{}{}
				}
			}
		}
	}
}

// checkOldestFirst returns an error wrapping [ErrStatementOrder] when
// the times of page go down anywhere.
func checkOldestFirst(page StatementItems) error {
	for i := 1; i < len(page); i++ {
		if page[i].Time.Before(page[i-1].Time.Time) {
			return fmt.Errorf("%w: operation %d is at %d, after one at %d",
				ErrStatementOrder, i, page[i].Time.Unix(), page[i-1].Time.Unix())
		}
	}

	return nil
}

// SearchContactsAll is the [Client.ContactsAll] counterpart for
// full-text search: it lazily iterates over every contact that
// matches query (INN, IBAN, document number, full name, PAN) via
// [Client.SearchContacts]. A query of 1 or 2 characters is refused as
// there: the iterator yields the [ErrInvalidRequest] error and stops,
// with no request made. A pageSize above 500 is sent as 500 on every page,
// as in [Client.ContactsAll]; an empty query and a pageSize of 0 or less are
// left out of the request.
func (c *Client) SearchContactsAll(ctx context.Context, query string, pageSize int) iter.Seq2[Contact, error] {
	pageSize = min(pageSize, maxContactsLimit)

	return func(yield func(Contact, error) bool) {
		offset := 0
		for {
			if err := ctx.Err(); err != nil {
				_ = yield(Contact{}, err)
				return
			}
			page, err := c.SearchContacts(ctx, query, pageSize, offset)
			if err != nil {
				_ = yield(Contact{}, err)
				return
			}
			for _, contact := range page.Contacts {
				if !yield(contact, nil) {
					return
				}
			}
			if !page.HasMore || len(page.Contacts) == 0 {
				return
			}
			offset += len(page.Contacts)
		}
	}
}
