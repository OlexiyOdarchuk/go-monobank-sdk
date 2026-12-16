package statement

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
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
}

// errBadRequest stands for the bank's 400 answers.
var errBadRequest = errors.New("fake bank: 400")

func (b *fakeBank) fetch(from, to time.Time) (bank.Transactions, error) {
	f, t := from.Unix(), to.Unix()
	b.requests = append(b.requests, [2]int64{f, t})
	if t <= f {
		return nil, fmt.Errorf("%w: Value 'to' must be greater than 'from' (%d..%d)", errBadRequest, f, t)
	}
	if t-f > 2682000 {
		return nil, fmt.Errorf("%w: Period must be no more than 31 days (%d..%d)", errBadRequest, f, t)
	}

	var page bank.Transactions
	for _, tx := range b.rows {
		if s := tx.Time.Unix(); s >= f && s <= t {
			page = append(page, tx)
		}
	}
	b.rnd.Shuffle(len(page), func(i, j int) { page[i], page[j] = page[j], page[i] })
	slices.SortStableFunc(page, func(x, y bank.Transaction) int {
		return cmp.Compare(y.Time.Unix(), x.Time.Unix())
	})
	if len(page) > bank.StatementMaxRows {
		page = page[:bank.StatementMaxRows]
	}
	switch b.order {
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
	for _, tx := range b.rows {
		if s := tx.Time.Unix(); s >= from && s <= to {
			ids = append(ids, tx.ID)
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
