package statement

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// pageOrder is the order in which fakeBank lists the rows of a page. The
// corporate spec says not to rely on it.
type pageOrder int

const (
	newestFirst pageOrder = iota
	oldestFirst
	shuffled
)

func (o pageOrder) String() string {
	return [...]string{"newest-first", "oldest-first", "shuffled"}[o]
}

// fakeBank serves a statement the way the corporate spec describes it:
// [from, to] inclusive in whole seconds, at most 500 rows, the newest
// ones kept ("повторіть запит, змінивши to на час (time) найстарішої"),
// and a 400 for from >= to, a period over 31 days + 1 hour, from not
// before the current time or to before the account was opened. Rows
// sharing a second are cut in a random order on every call.
type fakeBank struct {
	rows     bank.Transactions
	order    pageOrder
	rnd      *rand.Rand
	requests [][2]int64
	sorted   bool
	now      int64 // the bank's clock; 0 means after every request
	opened   int64 // when the account was opened; 0 means long ago
	full     int   // pages returned with StatementMaxRows rows
}

// firstAt is the index of the first row of the oldest-first rows at
// second s or later.
func firstAt(rows bank.Transactions, s int64) int {
	return sort.Search(len(rows), func(i int) bool { return rows[i].Time.Unix() >= s })
}

// errBadRequest stands for the bank's 400 answers.
var errBadRequest = errors.New("fake bank: 400")

func (b *fakeBank) fetch(from, to time.Time) (bank.Transactions, error) {
	f, t := from.Unix(), to.Unix()
	b.requests = append(b.requests, [2]int64{f, t})
	if len(b.requests) > maxRequests {
		return nil, errors.New("fake bank: too many requests")
	}
	if t <= f {
		return nil, fmt.Errorf("%w: Value 'to' must be greater than 'from' (%d..%d)", errBadRequest, f, t)
	}
	if t-f > 2682000 {
		return nil, fmt.Errorf("%w: Period must be no more than 31 days (%d..%d)", errBadRequest, f, t)
	}

	if b.now != 0 && f >= b.now {
		return nil, fmt.Errorf("%w: Value 'from' must be before current time (%d)", errBadRequest, f)
	}
	if t < b.opened {
		return nil, fmt.Errorf("%w: Value field 'to' out of bounds (%d)", errBadRequest, t)
	}

	if !b.sorted {
		slices.SortStableFunc(b.rows, func(x, y bank.Transaction) int {
			return cmp.Compare(x.Time.Unix(), y.Time.Unix())
		})
		b.sorted = true
	}
	// rows is oldest-first; the bank keeps the newest rows of [f, t].
	in := b.rows[firstAt(b.rows, f):firstAt(b.rows, t+1)]
	page := slices.Clone(in)
	if len(in) > bank.StatementMaxRows {
		// Rows newer than the cut second all fit; of the rows at the
		// cut second, a random subset fills the page.
		cut := in[len(in)-bank.StatementMaxRows].Time.Unix()
		k := firstAt(in, cut+1)
		atCut := slices.Clone(in[firstAt(in, cut):k])
		b.rnd.Shuffle(len(atCut), func(x, y int) { atCut[x], atCut[y] = atCut[y], atCut[x] })
		page = append(slices.Clone(in[k:]), atCut[:bank.StatementMaxRows-(len(in)-k)]...)
	}
	b.rnd.Shuffle(len(page), func(i, j int) { page[i], page[j] = page[j], page[i] })
	slices.SortStableFunc(page, func(x, y bank.Transaction) int {
		return cmp.Compare(y.Time.Unix(), x.Time.Unix())
	})
	if len(page) == bank.StatementMaxRows {
		b.full++
	}
	switch b.order {
	case newestFirst:
	case oldestFirst:
		slices.Reverse(page)
	case shuffled:
		b.rnd.Shuffle(len(page), func(i, j int) { page[i], page[j] = page[j], page[i] })
	}

	return page, nil
}

func newFakeBank(seed uint64, order pageOrder) *fakeBank {
	return &fakeBank{order: order, rnd: rand.New(rand.NewPCG(seed, seed^0x5eed))}
}

// add puts n rows at second s.
func (b *fakeBank) add(s int64, n int) {
	b.sorted = false
	for range n {
		b.rows = append(b.rows, bank.Transaction{
			ID:   strconv.Itoa(len(b.rows)),
			Time: epoch.NewSeconds(time.Unix(s, 0)),
		})
	}
}

// want lists the ids of the rows in [from, to], whole seconds.
func (b *fakeBank) want(from, to int64) []string {
	var ids []string
	for i := range b.rows {
		if s := b.rows[i].Time.Unix(); s >= from && s <= to {
			ids = append(ids, b.rows[i].ID)
		}
	}
	slices.Sort(ids)

	return ids
}

// rowsRange is [Range] over pages without unreadable rows.
func rowsRange(ctx context.Context, from, to, now time.Time, fetch bank.StatementFetcher, yield func(bank.Transaction) bool) (bool, error) {
	return Range(ctx, from, to, now, func(from, to time.Time) (*Page, error) {
		txs, err := fetch(from, to)

		return &Page{Rows: txs}, err
	}, func(tx bank.Transaction, _ error) bool { return yield(tx) })
}

// row is what the tests compare of a transaction; a whole one is large.
type row struct {
	id     string
	second int64
}

// rows is rowsAt with to for the clock.
func rows(t *testing.T, fetch bank.StatementFetcher, from, to time.Time) ([]row, error) {
	t.Helper()

	return rowsAt(t, to, fetch, from, to)
}

// rowsAt drains the range and returns the rows as they were yielded. It
// fails the test unless they came newest first, with no id twice.
func rowsAt(t *testing.T, now time.Time, fetch bank.StatementFetcher, from, to time.Time) ([]row, error) {
	t.Helper()
	var out []row
	seen := map[string]struct{}{}
	cont, err := rowsRange(context.Background(), from, to, now, fetch, func(tx bank.Transaction) bool {
		if _, dup := seen[tx.ID]; dup {
			t.Fatalf("row %s came twice", tx.ID)
		}
		seen[tx.ID] = struct{}{}
		r := row{tx.ID, tx.Time.Unix()}
		if len(out) > 0 && r.second > out[len(out)-1].second {
			t.Fatalf("row %s at %d is newer than the one before, at %d", r.id, r.second, out[len(out)-1].second)
		}
		out = append(out, r)

		return true
	})
	assert.True(t, cont, "yield never stopped the iteration")

	return out, err
}

func sortedIDs(rs []row) []string {
	var ids []string
	for _, r := range rs {
		ids = append(ids, r.id)
	}
	slices.Sort(ids)

	return ids
}

// missing lists the ids of want that got, sorted, does not have.
func missing(want, got []string) []string {
	return slices.DeleteFunc(slices.Clone(want), func(id string) bool {
		_, ok := slices.BinarySearch(got, id)

		return ok
	})
}

func drain(t *testing.T, b *fakeBank, from, to time.Time) ([]string, error) {
	t.Helper()
	out, err := rows(t, b.fetch, from, to)

	return sortedIDs(out), err
}

const t0 = int64(1_700_000_000)

var window = int64(bank.MaxStatementWindow / time.Second)

// P2/C4: a range one second longer than a window used to end with a
// request whose from equals to, which the bank answers with 400.
func TestRange_rangeOneSecondPastWindow(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.add(t0, 1)
	b.add(t0+window, 1)
	b.add(t0+window+1, 1)

	got, err := drain(t, b, time.Unix(t0, 0), time.Unix(t0+window+1, 0))
	require.NoError(t, err)
	assert.Equal(t, b.want(t0, t0+window+1), got)
	for _, r := range b.requests {
		assert.Less(t, r[0], r[1], "request %d..%d", r[0], r[1])
		assert.LessOrEqual(t, r[1]-r[0], window, "request %d..%d is over 31 days", r[0], r[1])
	}
}

// P2/C4: a range shorter than a second used to be sent as from == to.
func TestRange_subSecondRange(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.add(t0-1, 2) // outside the range, in the second the request borrows
	b.add(t0, 3)

	got, err := drain(t, b, time.Unix(t0, 0), time.Unix(t0, 500_000_000))
	require.NoError(t, err)
	assert.Equal(t, b.want(t0, t0), got)
}

// P2/C4: the API window is inclusive, so a range with to == from holds
// the rows of that second.
func TestRange_toEqualsFrom(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.add(t0-1, 2)
	b.add(t0, 3)
	b.add(t0+1, 2)

	got, err := drain(t, b, time.Unix(t0, 0), time.Unix(t0, 0))
	require.NoError(t, err)
	assert.Equal(t, b.want(t0, t0), got)
}

// #381: a reversed range is a mistake, not an empty statement.
func TestRange_toBeforeFrom(t *testing.T) {
	for _, to := range []time.Time{
		time.Unix(t0-1, 999_999_999), // under a second earlier, but in the second before
		time.Unix(t0-1, 0),
		time.Unix(t0-100*window, 0),
	} {
		b := newFakeBank(1, newestFirst)
		b.add(t0, 1)
		got, err := drain(t, b, time.Unix(t0, 0), to)
		require.ErrorIs(t, err, bank.ErrInvalidTimeRange, to)
		assert.ErrorContains(t, err, "is before from")
		assert.Empty(t, got)
		assert.Empty(t, b.requests)
	}
}

// Bounds are compared in whole seconds, so to earlier within the same
// second is that second, not a reversed range.
func TestRange_toBeforeFromWithinOneSecond(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.add(t0, 2)

	got, err := drain(t, b, time.Unix(t0, 900), time.Unix(t0, 100))
	require.NoError(t, err)
	assert.Equal(t, b.want(t0, t0), got)
}

// #381: windows go from to backwards, never overlap, are never a single
// second (the bank refuses from equal to to) and never exceed 31 days.
func TestRange_windows(t *testing.T) {
	const bankLimit = int64(2682000) // the spec: 31 days + 1 hour
	for name, tc := range map[string]struct {
		length int64
		want   [][2]int64 // offsets from the start of the range
	}{
		"one hour":                 {3600, [][2]int64{{0, 3600}}},
		"exactly 31 days":          {window, [][2]int64{{0, window}}},
		"31 days and 1 s":          {window + 1, [][2]int64{{2, window + 1}, {0, 1}}},
		"31 days and 2 s":          {window + 2, [][2]int64{{2, window + 2}, {0, 1}}},
		"31 days and 3 s":          {window + 3, [][2]int64{{3, window + 3}, {0, 2}}},
		"exactly 31 days + 1 hour": {bankLimit, [][2]int64{{3600, bankLimit}, {0, 3599}}},
		"three windows": {2*window + 100, [][2]int64{
			{window + 100, 2*window + 100}, {99, window + 99}, {0, 98}}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newFakeBank(1, newestFirst)
			var want [][2]int64
			for _, w := range tc.want {
				want = append(want, [2]int64{t0 + w[0], t0 + w[1]})
				b.add(t0+w[0], 1)
				b.add(t0+w[1], 1)
			}
			b.add(t0-1, 1)
			b.add(t0+tc.length+1, 1)

			got, err := drain(t, b, time.Unix(t0, 0), time.Unix(t0+tc.length, 0))
			require.NoError(t, err)
			assert.Equal(t, want, b.requests)
			assert.Equal(t, b.want(t0, t0+tc.length), got)
		})
	}
}

// Rows on both sides of a window edge, several in each second, come out
// once and in order, also when the page is cut at the edge.
func TestRange_sameSecondAtWindowEdge(t *testing.T) {
	hi := t0 + 2*window
	edge := hi - window // the first second of the newest window
	for _, n := range []int{3, bank.StatementMaxRows - 1} {
		for _, order := range []pageOrder{newestFirst, oldestFirst, shuffled} {
			b := newFakeBank(uint64(n), order)
			b.add(hi, 5)
			b.add(edge, n)
			b.add(edge-1, n)
			b.add(edge-2, 5)

			got, err := rows(t, b.fetch, time.Unix(t0, 0), time.Unix(hi, 0))
			require.NoError(t, err)
			assert.Equal(t, b.want(t0, hi), sortedIDs(got))
		}
	}
}

// A failed request keeps the rows read before it, and the documented way
// to go on (the same from, to at the last row, repeats dropped by id)
// gives the rest, wherever the failure was.
func TestRange_resumeAfterFailure(t *testing.T) {
	boom := errors.New("boom")
	lo, hi := t0, t0+2*window+500
	build := func() *fakeBank {
		b := newFakeBank(7, shuffled)
		b.add(hi, 2)
		for k := range int64(400) { // over two pages, cut inside a second
			b.add(hi-1000-k, 3)
		}
		b.add(hi-window, 4)
		b.add(hi-window-1, 4)
		b.add(lo, 3)

		return b
	}
	whole := build()
	all, err := rows(t, whole.fetch, time.Unix(lo, 0), time.Unix(hi, 0))
	require.NoError(t, err)
	require.Equal(t, whole.want(lo, hi), sortedIDs(all))
	require.Greater(t, len(whole.requests), 4)

	for fail := range whole.requests {
		b := build()
		got, err := rows(t, func(from, to time.Time) (bank.Transactions, error) {
			if len(b.requests) == fail {
				return nil, boom
			}

			return b.fetch(from, to)
		}, time.Unix(lo, 0), time.Unix(hi, 0))
		require.ErrorIs(t, err, boom)
		require.ErrorContains(t, err, "range ")
		if fail == 0 {
			require.Empty(t, got)

			continue
		}
		require.NotEmpty(t, got)

		last := got[len(got)-1].second
		assert.Empty(t, missing(b.want(last+1, hi), sortedIDs(got)), "every row newer than the last one is there")

		rest, err := rows(t, build().fetch, time.Unix(lo, 0), time.Unix(last, 0))
		require.NoError(t, err)
		union := slices.Concat(sortedIDs(got), sortedIDs(rest))
		slices.Sort(union)
		assert.Equal(t, whole.want(lo, hi), slices.Compact(union))
	}
}

// Walking from to backwards, a to far ahead would put the first windows
// in the future, which the bank answers with 400. The walk starts an hour
// after now at most, so it costs at most one request more than one that
// ends now: when the extra hour does not fit the last window.
func TestRange_toInTheFuture(t *testing.T) {
	const day, now = int64(86400), t0
	for name, tc := range map[string]struct{ to, start int64 }{
		"now":               {now, now},
		"now + 1 s":         {now + 1, now + 1},
		"now + 1 h":         {now + 3600, now + 3600},
		"now + 1 h and 1 s": {now + 3601, now + 3600},
		"now + 20 days":     {now + 20*day, now + 3600},
		"now + 40 days":     {now + 40*day, now + 3600},
		"now + 100 years":   {now + 36500*day, now + 3600},
	} {
		for back, requests := range map[int64]int{10 * day: 1, 31 * day: 1, 40 * day: 2} {
			if back == 31*day && tc.start > now {
				requests++
			}
			t.Run(fmt.Sprintf("%s, from %d days ago", name, back/day), func(t *testing.T) {
				b := newFakeBank(1, shuffled)
				b.now = now
				b.add(now, 2)
				b.add(now-day, 1)
				b.add(now-5*day, 1)
				b.add(now-31*day, 1)
				b.add(now-35*day, 1)

				got, err := rowsAt(t, time.Unix(now, 0), b.fetch, time.Unix(now-back, 0), time.Unix(tc.to, 0))
				require.NoError(t, err)
				assert.Equal(t, b.want(now-back, now), sortedIDs(got))
				assert.Equal(t, tc.start, b.requests[0][1])
				assert.Len(t, b.requests, requests)
			})
		}
	}
}

// A from in the future never loops: within the slack the bank answers,
// past it there is nothing to ask for.
func TestRange_fromInTheFuture(t *testing.T) {
	now := t0
	for _, tc := range []struct {
		from, to int64
		want     error
		requests int
	}{
		{now + 1, now + 100*window, errBadRequest, 1},
		{now + 3600, now + 100*window, errBadRequest, 1},
		{now + 3601, now + 100*window, bank.ErrInvalidTimeRange, 0},
		{now + window, now + 2*window, bank.ErrInvalidTimeRange, 0},
		{now + 1, now, bank.ErrInvalidTimeRange, 0},
	} {
		b := newFakeBank(1, newestFirst)
		b.now = now
		got, err := rowsAt(t, time.Unix(now, 0), b.fetch, time.Unix(tc.from, 0), time.Unix(tc.to, 0))
		require.ErrorIs(t, err, tc.want, "from now%+d", tc.from-now)
		assert.Empty(t, got)
		assert.Len(t, b.requests, tc.requests)
	}
}

// A range that starts before the account was opened ends with the bank's
// 400, after every row there is.
func TestRange_beforeAccountOpened(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.opened = t0 + 2*window
	b.add(b.opened, 2)
	b.add(t0+3*window, 1)
	got, err := drain(t, b, time.Unix(t0, 0), time.Unix(t0+3*window, 0))
	require.ErrorIs(t, err, errBadRequest)
	assert.Equal(t, b.want(t0, t0+3*window), got)
}

// yield returning false ends the walk at the newest rows.
func TestRange_stop(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.add(t0, 1)
	b.add(t0+3*window, 1)
	var got []int64
	cont, err := rowsRange(context.Background(), time.Unix(t0, 0), time.Unix(t0+3*window, 0), time.Unix(t0+3*window, 0), b.fetch,
		func(tx bank.Transaction) bool {
			got = append(got, tx.Time.Unix())

			return false
		})
	require.NoError(t, err)
	assert.False(t, cont)
	assert.Equal(t, []int64{t0 + 3*window}, got)
	assert.Len(t, b.requests, 1)
}

// A cancelled context stops the walk before the next window.
func TestRange_cancelled(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.add(t0+3*window, 1)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := rowsRange(ctx, time.Unix(t0, 0), time.Unix(t0+3*window, 0), time.Unix(t0+3*window, 0), b.fetch,
		func(bank.Transaction) bool {
			cancel()

			return true
		})
	require.ErrorIs(t, err, context.Canceled)
	assert.Len(t, b.requests, 1)
}

// Fractions of a second are dropped from both ends, as the API counts in
// whole seconds; the request never carries them.
func TestRange_fractionalBounds(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	b.add(t0, 1)
	b.add(t0+window+1, 1)

	got, err := drain(t, b, time.Unix(t0, 300), time.Unix(t0+window+1, 900))
	require.NoError(t, err)
	assert.Equal(t, b.want(t0, t0+window+1), got)
}

// maxRequests bounds one drain, so a pager that loops fails the test
// instead of hanging it.
const maxRequests = 2000

// randomStatement builds a statement for the property test: bursts of
// rows, several rows per second, more than 500 rows over one or two
// adjacent seconds, seconds at the cap or over it, rows on the window
// edges and just outside the range. It returns the bank and the range
// in whole seconds.
func randomStatement(seed uint64) (b *fakeBank, lo, hi int64) {
	rnd := rand.New(rand.NewPCG(seed, 0x57a7))
	b = newFakeBank(seed, pageOrder(seed%3))
	spans := []int64{0, 1, 2, 59, 3600, window - 1, window, window + 1, window + 2,
		2 * window, 2*window + 1, 2*window + 2, 70 * 86400}

	lo = t0 + rnd.Int64N(1000)
	hi = lo + spans[rnd.IntN(len(spans))]
	if rnd.IntN(4) == 0 {
		hi = lo + rnd.Int64N(70*86400)
	}
	edges := []int64{lo - 1, lo, lo + 1, hi - 1, hi, hi + 1,
		lo + window - 1, lo + window, lo + window + 1,
		hi - window - 1, hi - window, hi - window + 1}
	for range 1 + rnd.IntN(10) {
		s := lo - 2 + rnd.Int64N(hi-lo+5)
		if rnd.IntN(4) == 0 {
			s = edges[rnd.IntN(len(edges))]
		}
		switch rnd.IntN(8) {
		case 0: // over 500 rows across two adjacent seconds, under 500 in each
			a := 1 + rnd.IntN(bank.StatementMaxRows-1)
			b.add(s, a)
			b.add(s+1, min(bank.StatementMaxRows-1, bank.StatementMaxRows-a+1+rnd.IntN(300)))
		case 1: // a run of seconds with several rows each
			for k := range int64(1 + rnd.IntN(400)) {
				b.add(s+k, 1+rnd.IntN(4))
			}
		case 2: // sometimes one second at the cap or over it
			if rnd.IntN(3) == 0 {
				b.add(s, bank.StatementMaxRows+rnd.IntN(50))
			}
		case 3: // just under the cap in one second
			b.add(s, bank.StatementMaxRows-1-rnd.IntN(3))
		default:
			b.add(s, 1+rnd.IntN(6))
		}
	}

	return b, lo, hi
}

// overflows reports whether a second in [lo, hi] holds 500 rows or more.
func (b *fakeBank) overflows(lo, hi int64) bool {
	perSecond := map[int64]int{}
	for i := range b.rows {
		if s := b.rows[i].Time.Unix(); s >= lo && s <= hi {
			perSecond[s]++
			if perSecond[s] >= bank.StatementMaxRows {
				return true
			}
		}
	}

	return false
}

// TestRange_property drains random statements and checks that every row
// in the range comes out exactly once, newest first, or that the drain ends with
// [bank.ErrStatementOverflow] exactly when some second in the range
// holds 500 rows or more, after every row newer than it. It also checks every request against the
// bank's rules.
func TestRange_property(t *testing.T) {
	t.Parallel()
	const statements = 300
	var drained, overflowed int
	for seed := uint64(1); seed <= statements; seed++ {
		b, lo, hi := randomStatement(seed)
		frac := rand.New(rand.NewPCG(seed, 0xf2ac))
		// rows also checks the order and that no row comes twice.
		out, err := rows(t, b.fetch, time.Unix(lo, frac.Int64N(1e9)), time.Unix(hi, frac.Int64N(1e9)))
		got := sortedIDs(out)

		name := fmt.Sprintf("seed=%d order=%v range=%d..%d rows=%d", seed, b.order, lo, hi, len(b.rows))
		for _, r := range b.requests {
			require.Less(t, r[0], r[1], name)
			require.LessOrEqual(t, r[1]-r[0], window, name)
		}
		if b.full > 0 {
			drained++
		}
		want := b.want(lo, hi)
		if !b.overflows(lo, hi) {
			require.NoError(t, err, name)
			require.Equal(t, want, got, name)

			continue
		}
		overflowed++
		var overflow *bank.StatementOverflowError
		require.ErrorAs(t, err, &overflow, name)
		require.Empty(t, missing(b.want(overflow.Second.Unix()+1, hi), got), "rows newer than the overflow are missing: %s", name)
		for _, id := range got {
			_, ok := slices.BinarySearch(want, id)
			require.True(t, ok, "row %s outside the range: %s", id, name)
		}
	}
	t.Logf("%d of %d statements needed more than one page, %d overflowed", drained, statements, overflowed)
	// The generator must keep producing both, or the test proves little.
	assert.Greater(t, drained, 100)
	assert.Greater(t, overflowed, 20)
}
