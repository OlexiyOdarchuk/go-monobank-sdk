package bank

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vtopc/epoch"
)

// fakeStatement is a backing store of transactions ordered newest-first,
// served exactly the way Mono's /personal/statement behaves: filtered to
// [from, to] (inclusive, second resolution), newest-first, capped to
// StatementMaxRows rows with no offset cursor.
type fakeStatement struct {
	all     Transactions // newest-first
	fetches int
	// oldestFirst lists each page oldest-first. The bank still keeps
	// the newest rows; the corporate spec says not to rely on the order.
	oldestFirst bool
	// maxFetches, when set, fails later fetches, so a pager that loops
	// fails the test instead of hanging it.
	maxFetches int
}

func newFakeStatement(n int, newest time.Time, step time.Duration) *fakeStatement {
	txs := make(Transactions, n)
	for i := range txs {
		txs[i] = Transaction{
			ID:   strconv.Itoa(i),
			Time: epoch.NewSeconds(newest.Add(-time.Duration(i) * step)),
		}
	}
	return &fakeStatement{all: txs}
}

func (f *fakeStatement) fetch(from, to time.Time) (Transactions, error) {
	f.fetches++
	if f.maxFetches > 0 && f.fetches > f.maxFetches {
		return nil, fmt.Errorf("fake: more than %d fetches", f.maxFetches)
	}
	var out Transactions
	for _, tx := range f.all { // already newest-first
		t := tx.Time.Time.Unix()
		if t >= from.Unix() && t <= to.Unix() {
			out = append(out, tx)
			if len(out) == StatementMaxRows {
				break
			}
		}
	}
	if f.oldestFirst {
		slices.Reverse(out)
	}
	return out, nil
}

func collect(t *testing.T, fs *fakeStatement, from, to time.Time) Transactions {
	t.Helper()
	var got Transactions
	cont, err := DrainWindow(from, to, fs.fetch, func(tx Transaction) bool {
		got = append(got, tx)
		return true
	})
	require.NoError(t, err)
	require.True(t, cont)
	return got
}

func TestDrainWindow_BelowCap_SingleFetch(t *testing.T) {
	newest := time.Unix(1_700_000_000, 0)
	fs := newFakeStatement(StatementMaxRows-1, newest, time.Minute)

	got := collect(t, fs, newest.Add(-time.Hour*24*40), newest.Add(time.Minute))

	assert.Len(t, got, StatementMaxRows-1)
	assert.Equal(t, 1, fs.fetches, "below the cap must not trigger extra fetches")
}

func TestDrainWindow_OverCap_DrainsAll(t *testing.T) {
	const n = StatementMaxRows*2 + 250 // 1250: needs 3 fetches
	newest := time.Unix(1_700_000_000, 0)
	fs := newFakeStatement(n, newest, time.Minute)

	got := collect(t, fs, newest.Add(-time.Duration(n+10)*time.Minute), newest.Add(time.Minute))

	require.Len(t, got, n, "every transaction in the window must be drained")
	assert.Equal(t, 3, fs.fetches)

	// Newest-first, strictly descending, no duplicates.
	seen := make(map[string]bool, n)
	for i, tx := range got {
		assert.False(t, seen[tx.ID], "duplicate id %s", tx.ID)
		seen[tx.ID] = true
		if i > 0 {
			assert.False(t, tx.Time.Time.After(got[i-1].Time.Time),
				"order broken at %d", i)
		}
	}
}

func TestDrainWindow_EarlyStop(t *testing.T) {
	newest := time.Unix(1_700_000_000, 0)
	fs := newFakeStatement(StatementMaxRows*2, newest, time.Minute)

	var got Transactions
	cont, err := DrainWindow(newest.Add(-time.Hour*48), newest.Add(time.Minute),
		fs.fetch,
		func(tx Transaction) bool { got = append(got, tx); return len(got) < 10 },
	)
	require.NoError(t, err)
	assert.False(t, cont, "yield returning false must report cont=false")
	assert.Len(t, got, 10)
	assert.Equal(t, 1, fs.fetches, "early stop must not fetch the next page")
}

func TestDrainWindow_FetchError(t *testing.T) {
	want := assert.AnError
	cont, err := DrainWindow(time.Unix(1, 0), time.Unix(100, 0),
		func(_, _ time.Time) (Transactions, error) { return nil, want },
		func(Transaction) bool { return true },
	)
	assert.ErrorIs(t, err, want)
	_ = cont
}

// TestDrainWindow_SameSecondOverflowWithinReach is the case the naive
// "shift to by -1s" approach would silently drop: a full page whose
// oldest row shares its second with a few rows past the page cut, but
// the second as a whole holds fewer than the cap. Dedup must recover
// them instead of losing them.
func TestDrainWindow_SameSecondOverflowWithinReach(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	const tail = 3 // rows sharing the oldest second, beyond the page cut
	txs := make(Transactions, StatementMaxRows+tail)
	for i := range StatementMaxRows - 1 {
		txs[i] = Transaction{ID: strconv.Itoa(i), Time: epoch.NewSeconds(t0.Add(-time.Duration(i) * time.Second))}
	}
	// Last (StatementMaxRows-1) of the page plus `tail` extras all land
	// on the same second, so the first page cuts mid-second.
	boundary := t0.Add(-time.Duration(StatementMaxRows-1) * time.Second)
	for i := StatementMaxRows - 1; i < StatementMaxRows+tail; i++ {
		txs[i] = Transaction{ID: strconv.Itoa(i), Time: epoch.NewSeconds(boundary)}
	}
	fs := &fakeStatement{all: txs}

	got := collect(t, fs, t0.Add(-time.Hour), t0.Add(time.Second))

	require.Len(t, got, StatementMaxRows+tail, "boundary-second overflow must be recovered, not dropped")
	assert.Equal(t, 2, fs.fetches)
	seen := make(map[string]bool, len(got))
	for _, tx := range got {
		assert.False(t, seen[tx.ID], "duplicate id %s", tx.ID)
		seen[tx.ID] = true
	}
}

// P3/C5: a full page listed oldest-first used to be re-anchored on its
// last row, the newest one, so the same 500 rows came back forever.
func TestDrainWindow_OldestFirstPages(t *testing.T) {
	const n = StatementMaxRows + 100
	newest := time.Unix(1_700_000_000, 0)
	fs := newFakeStatement(n, newest, time.Second)
	fs.oldestFirst = true
	fs.maxFetches = 10

	got := collect(t, fs, newest.Add(-time.Hour), newest)

	require.Len(t, got, n)
	seen := make(map[string]bool, n)
	for i, tx := range got {
		assert.False(t, seen[tx.ID], "duplicate id %s", tx.ID)
		seen[tx.ID] = true
		if i > 0 {
			assert.False(t, tx.Time.After(got[i-1].Time.Time), "not newest-first at %d", i)
		}
	}
	assert.Equal(t, 2, fs.fetches)
}

// P3/C5: when 500 or more rows share one second, the rows past the cap
// cannot be fetched (no cursor within a second). This used to end
// without an error, silently dropping them.
func TestDrainWindow_SaturatedSecond(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	for _, from := range []time.Time{at, at.Add(-time.Hour)} {
		fs := newFakeStatement(StatementMaxRows+100, at, 0) // all share the same second
		fs.maxFetches = 10

		var got Transactions
		_, err := DrainWindow(from, at.Add(time.Minute), fs.fetch, func(tx Transaction) bool {
			got = append(got, tx)

			return true
		})

		require.ErrorIs(t, err, ErrStatementOverflow, from)
		var oe *StatementOverflowError
		require.True(t, errors.As(err, &oe))
		assert.Equal(t, at.Unix(), oe.Second.Unix())
		assert.Len(t, got, StatementMaxRows, "the rows that could be fetched come out once")
	}
}

// A server that ignores to (monobanktest.WithStatement answers every
// window with the same rows) sends rows newer than the window. They
// used to count towards a full page, so this failed as 500 or more
// transactions in a second that holds one.
func TestDrainWindow_ServerIgnoresTo(t *testing.T) {
	newest := time.Unix(1_700_000_000, 0)
	all := newFakeStatement(StatementMaxRows+100, newest, time.Second).all
	for _, tc := range []struct {
		name    string
		to      time.Time
		want    Transactions
		fetches int
	}{
		{"all rows in the window", newest, all, 2},
		{"most rows newer than the window", newest.Add(-StatementMaxRows * time.Second), all[StatementMaxRows:], 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetches := 0
			fetch := func(_, _ time.Time) (Transactions, error) {
				fetches++
				if fetches > 10 {
					return nil, errors.New("fake: more than 10 fetches")
				}

				return all, nil
			}

			var got Transactions
			cont, err := DrainWindow(newest.Add(-time.Hour), tc.to, fetch, func(tx Transaction) bool {
				got = append(got, tx)

				return true
			})

			require.NoError(t, err)
			assert.True(t, cont)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.fetches, fetches)
		})
	}
}

// A server that ignores to and caps the response never sends the rows
// past the cap, so ending without an error would pass off a cut
// statement as a complete one.
func TestDrainWindow_ServerIgnoresToAndCaps(t *testing.T) {
	newest := time.Unix(1_700_000_000, 0)
	all := newFakeStatement(StatementMaxRows+100, newest, time.Second).all
	fetches := 0
	fetch := func(_, _ time.Time) (Transactions, error) {
		fetches++
		if fetches > 10 {
			return nil, errors.New("fake: more than 10 fetches")
		}

		return all[:StatementMaxRows], nil
	}

	var got Transactions
	_, err := DrainWindow(newest.Add(-time.Hour), newest, fetch, func(tx Transaction) bool {
		got = append(got, tx)

		return true
	})

	require.ErrorContains(t, err, "ignored to")
	assert.NotErrorIs(t, err, ErrStatementOverflow)
	assert.Equal(t, all[:StatementMaxRows], got, "the rows that came are passed on once")
	assert.Equal(t, 2, fetches)
}

// A row without a time cannot be placed in the window. Read as the zero
// time it would be skipped as older than from, and as the oldest row of a
// full page it would end the loop with rows of the window unread, all
// without an error. The wire spellings are the ones the SDK reads as an
// unset time.
func TestDrainWindow_RowWithoutTimeIsAnError(t *testing.T) {
	const n = StatementMaxRows + 100 // a window that needs two fetches
	newest := time.Unix(1_700_000_000, 0)
	from, to := newest.Add(-time.Duration(n+10)*time.Minute), newest.Add(time.Minute)

	for name, tc := range map[string]struct {
		row      string // the row without a time, as it comes on the wire
		position int    // its place on the page, from 0
		fetch    int    // the fetch that carries it, from 1
		want     string
	}{
		"null, first of the first page":    {`{"id":"no-time","time":null}`, 0, 1, "row 1 of 500"},
		"null, middle of the first page":   {`{"id":"no-time","time":null}`, 250, 1, "row 251 of 500"},
		"null, oldest of the first page":   {`{"id":"no-time","time":null}`, StatementMaxRows - 1, 1, "row 500 of 500"},
		"absent, middle of the first page": {`{"id":"no-time"}`, 250, 1, "row 251 of 500"},
		"null, last page":                  {`{"id":"no-time","time":null}`, 10, 2, "row 11 of 101"},
	} {
		t.Run(name, func(t *testing.T) {
			var bad Transaction
			require.NoError(t, json.Unmarshal([]byte(tc.row), &bad))
			require.True(t, bad.Time.IsZero())

			fs := newFakeStatement(n, newest, time.Minute)
			var got Transactions
			cont, err := DrainWindow(from, to, func(f, t time.Time) (Transactions, error) {
				page, err := fs.fetch(f, t)
				if err == nil && fs.fetches == tc.fetch {
					page[tc.position] = bad
				}

				return page, err
			}, func(tx Transaction) bool {
				got = append(got, tx)

				return true
			})

			require.Error(t, err)
			assert.True(t, cont)
			assert.Contains(t, err.Error(), tc.want)
			// The error names the row, not what it holds.
			assert.NotContains(t, err.Error(), "no-time")
			// The rows of earlier pages were passed on; none of the bad page.
			assert.Len(t, got, (tc.fetch-1)*StatementMaxRows)
			assert.Equal(t, tc.fetch, fs.fetches, "it stops at the bad page")
		})
	}
}

// A row with a real time of 0 (the Unix epoch) is a time, not a missing one:
// it is a row before from, which is skipped, and not an error.
func TestDrainWindow_EpochZeroRowIsNotMissing(t *testing.T) {
	var tx Transaction
	require.NoError(t, json.Unmarshal([]byte(`{"id":"epoch","time":0}`), &tx))
	require.False(t, tx.Time.IsZero())

	var got Transactions
	_, err := DrainWindow(time.Unix(1, 0), time.Unix(10, 0),
		func(_, _ time.Time) (Transactions, error) { return Transactions{tx}, nil },
		func(tx Transaction) bool {
			got = append(got, tx)

			return true
		})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestDrainWindowReversed(t *testing.T) {
	cont, err := DrainWindow(time.Unix(10, 0), time.Unix(9, 999999999),
		func(time.Time, time.Time) (Transactions, error) { t.Fatal("unexpected fetch"); return nil, nil },
		func(Transaction) bool { t.Fatal("unexpected row"); return false })
	require.ErrorIs(t, err, ErrInvalidTimeRange)
	assert.True(t, cont)
}
