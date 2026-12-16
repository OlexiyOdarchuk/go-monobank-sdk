package bank

import "time"

// StatementMaxRows is the maximum number of transactions a single
// /personal/statement (or the corporate equivalent) response contains.
// Mono caps the result set at this many rows, ordered newest-first, and
// exposes no offset cursor: when a response comes back full, older
// transactions in the requested window were truncated and have to be
// fetched again with a smaller `to`.
//
// The current spec (personal v250818, corporate v260831) documents the
// window (2682000 s) and the 1-call-per-60-s limit, but not the
// 500-row cap or the newest-first order. Both come from earlier
// versions of Mono's docs and from independent community clients
// (https://github.com/andrew-demb/monobank-api-community-docs); treat
// them as observed behavior rather than a published contract.
const StatementMaxRows = 500

// StatementFetcher fetches a single statement window [from, to]
// (inclusive). It is the per-client closure [DrainWindow] calls one or
// more times to work around the [StatementMaxRows] cap.
type StatementFetcher func(from, to time.Time) (Transactions, error)

// DrainWindow yields every transaction in [from, to], transparently
// working around Mono's [StatementMaxRows]-per-response cap.
//
// Mono returns transactions newest-first and silently truncates the
// response to the newest StatementMaxRows rows without an offset cursor
// (observed behavior, not stated in the current spec — see
// [StatementMaxRows]). The re-anchoring below relies on that order.
// When a response is full, DrainWindow re-anchors the upper bound to the
// oldest second it just saw and fetches again, deduplicating by
// transaction id so the overlap on that boundary second is not
// re-yielded. This mirrors the same-second-safe strategy
// [github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business.Client.StatementAll]
// uses — shifting `to` by a whole second instead would drop any rows
// sharing the boundary second past the cut.
//
// Each transaction is passed to yield once, newest-first; yield reports
// whether to continue (the [iter.Seq] convention). DrainWindow returns
// cont=false when yield stopped iteration early, and a non-nil error
// only when a fetch fails.
//
// The seen-id set is bounded to a single second's worth of rows (it is
// reset whenever the boundary second moves earlier). The only data this
// cannot reach is more than StatementMaxRows transactions sharing one
// exact second: there is no API cursor to page within a second, so once
// the cap's worth of that second is drained the loop guard stops rather
// than spinning. For a per-account statement that is unreachable in
// practice.
func DrainWindow(from, to time.Time, fetch StatementFetcher, yield func(Transaction) bool) (cont bool, err error) {
	// seen holds ids already yielded at exactly boundarySecond. Rows at
	// newer seconds cannot reappear (cursorTo excludes them); rows at
	// older seconds have not been seen yet — so only the boundary second
	// needs remembering, and seen resets when that second moves.
	seen := make(map[string]struct{})
	var boundarySecond time.Time

	lo := time.Unix(from.Unix(), 0)
	if to.Unix() < lo.Unix() {
		return true, nil
	}
	for cursorTo := time.Unix(to.Unix(), 0); ; {
		// The bank answers from == to with 400 ("Value 'to' must be
		// greater than 'from'"), so a one-second window borrows the
		// second before it; rows from that second are skipped below.
		reqFrom := lo
		if reqFrom.Equal(cursorTo) {
			reqFrom = lo.Add(-time.Second)
		}
		chunk, err := fetch(reqFrom, cursorTo)
		if err != nil {
			return true, err
		}
		if len(chunk) == 0 {
			return true, nil
		}

		newly := 0
		for _, tx := range chunk {
			if tx.Time.Before(lo) || tx.Time.After(cursorTo) {
				continue
			}
			if _, dup := seen[tx.ID]; dup {
				continue
			}
			if !yield(tx) {
				return false, nil
			}
			newly++
		}

		// Below the cap: the window is fully drained.
		if len(chunk) < StatementMaxRows {
			return true, nil
		}

		// No progress on a full page means more than the cap share the
		// boundary second; the remainder is unreachable. Stop.
		if newly == 0 {
			return true, nil
		}

		// Full page: rows may remain at or before the oldest row (chunk
		// is newest-first, so that is the last). Re-anchor to its second
		// and remember the ids already emitted there.
		oldest := chunk[len(chunk)-1].Time.Time
		if oldest.Before(lo) {
			// The page reaches past the window, so the whole window
			// fitted in it.
			return true, nil
		}
		if !oldest.Equal(boundarySecond) {
			seen = make(map[string]struct{})
			boundarySecond = oldest
		}
		for _, tx := range chunk {
			if tx.Time.Time.Equal(oldest) {
				seen[tx.ID] = struct{}{}
			}
		}
		cursorTo = oldest
	}
}
