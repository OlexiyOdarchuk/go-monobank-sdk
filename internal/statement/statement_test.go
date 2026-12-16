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
// and a 400 for from >= to or a period over 31 days + 1 hour. Rows
// sharing a second are cut in a random order on every call.
type fakeBank struct {
	rows     bank.Transactions
	order    pageOrder
	rnd      *rand.Rand
	requests [][2]int64
	sorted   bool
	full     int // pages returned with StatementMaxRows rows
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

func drain(t *testing.T, b *fakeBank, from, to time.Time) ([]string, error) {
	t.Helper()
	var ids []string
	_, err := Range(context.Background(), from, to, b.fetch, func(tx bank.Transaction) bool {
		ids = append(ids, tx.ID)

		return true
	})
	slices.Sort(ids)

	return ids, err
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

func TestRange_toBeforeFromFetchesNothing(t *testing.T) {
	b := newFakeBank(1, newestFirst)
	got, err := drain(t, b, time.Unix(t0, 0), time.Unix(t0-1, 0))
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Empty(t, b.requests)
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
		lo + window - 1, lo + window, lo + window + 1}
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
// in the range comes out exactly once, or that the drain ends with
// [bank.ErrStatementOverflow] exactly when some second in the range
// holds 500 rows or more. It also checks every request against the
// bank's rules.
func TestRange_property(t *testing.T) {
	const statements = 300
	var drained, overflowed int
	for seed := uint64(1); seed <= statements; seed++ {
		b, lo, hi := randomStatement(seed)
		frac := rand.New(rand.NewPCG(seed, 0xf2ac))
		got, err := drain(t, b, time.Unix(lo, frac.Int64N(1e9)), time.Unix(hi, frac.Int64N(1e9)))

		name := fmt.Sprintf("seed=%d order=%v range=%d..%d rows=%d", seed, b.order, lo, hi, len(b.rows))
		for _, r := range b.requests {
			require.Less(t, r[0], r[1], name)
			require.LessOrEqual(t, r[1]-r[0], window, name)
		}
		require.Equal(t, len(got), len(slices.Compact(slices.Clone(got))), "duplicate rows: %s", name)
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
		require.ErrorIs(t, err, bank.ErrStatementOverflow, name)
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
