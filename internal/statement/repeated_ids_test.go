package statement

import (
	"context"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// put adds one row with a chosen id. Its Amount is its serial number, so a
// test can tell rows that share an id.
func (b *fakeBank) put(s int64, id string) {
	b.sorted = false
	b.rows = append(b.rows, bank.Transaction{
		ID:     id,
		Time:   epoch.NewSeconds(time.Unix(s, 0)),
		Amount: money.Money{Minor: int64(len(b.rows))},
	})
}

// serials walks [from, to] and lists the serial numbers it gave, sorted.
func serials(b *fakeBank, from, to int64) ([]int64, error) {
	var out []int64
	_, err := Range(context.Background(), time.Unix(from, 0), time.Unix(to, 0), time.Unix(to, 0),
		func(from, to time.Time) (bank.Transactions, error) {
			page, err := b.fetch(from, to)
			// Rows with an id change from page to page, as holds do.
			for i := range page {
				page[i].Hold = page[i].ID != "" && len(b.requests)%2 == 0
			}

			return page, err
		},
		func(tx bank.Transaction) bool {
			out = append(out, tx.Amount.Minor)

			return true
		})
	slices.Sort(out)

	return out, err
}

// The page is cut inside a second that holds rows with one id. The next
// page has that second again, so the walk drops as many rows of the id as
// it has given, not all of them.
func TestRange_oneIDTwiceAtCutSecond(t *testing.T) {
	for _, id := range []string{"X", ""} {
		for seed := range uint64(20) {
			b := newFakeBank(seed, shuffled)
			b.add(t0+10, bank.StatementMaxRows-1)
			b.put(t0, id)
			b.put(t0, id)
			b.put(t0, id)

			got, err := serials(b, t0-100, t0+10)
			require.NoError(t, err)
			// add leaves Amount 0 on its rows; the three have 499-501.
			assert.Equal(t, []int64{499, 500, 501}, got[len(got)-3:])
			assert.Len(t, got, bank.StatementMaxRows+2)
		}
	}
}

// secondPage walks a window whose first page is cut inside second t0 after
// the first of the rows given, and whose second page has the rows of next.
func secondPage(t *testing.T, first bank.Transaction, next ...bank.Transaction) []bank.Transaction {
	t.Helper()
	b := newFakeBank(1, newestFirst)
	b.add(t0+10, bank.StatementMaxRows-1)
	calls := 0
	var got []bank.Transaction
	_, err := Range(context.Background(), time.Unix(t0-100, 0), time.Unix(t0+10, 0), time.Unix(t0+10, 0),
		func(from, to time.Time) (bank.Transactions, error) {
			calls++
			if calls > 1 {
				return next, nil
			}
			page, err := b.fetch(from, to)

			return append(page, first), err
		}, func(tx bank.Transaction) bool {
			got = append(got, tx)

			return true
		})
	require.NoError(t, err)
	require.Equal(t, 2, calls)

	return got[bank.StatementMaxRows-1:]
}

// The bank does not promise an order, so the second page may list the cut
// second another way, and a hold may have settled in between. The payment is
// given once and its reversal, with the same id, is not lost.
func TestRange_paymentAndReversalWithOneID(t *testing.T) {
	at := epoch.NewSeconds(time.Unix(t0, 0))
	payment := bank.Transaction{ID: "X", Time: at, Amount: money.Money{Minor: -100}, Hold: true}
	settled, reversal := payment, payment
	settled.Hold = false
	reversal.Amount.Minor = 100

	for name, again := range map[string]bank.Transaction{"unchanged": payment, "settled": settled} {
		for order, next := range map[string]bank.Transactions{
			"payment first":  {again, reversal},
			"reversal first": {reversal, again},
		} {
			t.Run(name+", "+order, func(t *testing.T) {
				assert.Equal(t, []bank.Transaction{payment, reversal}, secondPage(t, payment, next...))
			})
		}
	}
	t.Run("only the reversal is left", func(t *testing.T) {
		assert.Equal(t, []bank.Transaction{payment, reversal}, secondPage(t, payment, reversal))
	})
}

// Of two rows with one id and one amount the one already given is told by
// its other fields. Rows without an id are told by all of them only.
func TestRange_otherFieldsTellRowsApart(t *testing.T) {
	at := epoch.NewSeconds(time.Unix(t0, 0))
	for _, id := range []string{"X", ""} {
		one := bank.Transaction{ID: id, Time: at, Amount: money.Money{Minor: -100}, Description: "one"}
		two := one
		two.Description = "two"
		assert.Equal(t, []bank.Transaction{one, two}, secondPage(t, one, two, one), "id %q", id)
		assert.Equal(t, []bank.Transaction{one, one}, secondPage(t, one, one, one), "id %q: equal rows", id)
	}
	hold := bank.Transaction{ID: "X", Time: at, Amount: money.Money{Minor: -100}, Hold: true}
	settled := hold
	settled.Hold = false
	assert.Equal(t, []bank.Transaction{hold, settled}, secondPage(t, hold, settled, settled), "two settled holds, one given before")

	one := bank.Transaction{Time: at, Amount: money.Money{Minor: -100}, Description: "one"}
	two := one
	two.Description = "two"
	assert.Equal(t, []bank.Transaction{one, two}, secondPage(t, one, two), "without an id")
}

// Whatever the ids are and however the bank orders a second that it sends
// again, the walk gives every row of the bank once. When a
// second holds 500 rows or more it stops with the overflow error, having
// given every newer row once and no row twice.
func TestRange_repeatedAndEmptyIDsProperty(t *testing.T) {
	ids := []string{"", "", "a", "b", "c"}
	var overflows, cut int
	for seed := range uint64(300) {
		rnd := rand.New(rand.NewPCG(seed, 0x1d5))
		b := newFakeBank(seed, pageOrder(seed%3))
		s, full := t0, int64(0)
		for range 3 + rnd.IntN(12) {
			s += 1 + rnd.Int64N(3)
			n := 1 + rnd.IntN(300)
			switch rnd.IntN(12) {
			case 0:
				n = bank.StatementMaxRows - 1
			case 1:
				n = bank.StatementMaxRows + rnd.IntN(2)
				full = s
			}
			for range n {
				b.put(s, ids[rnd.IntN(len(ids))])
			}
		}

		var want []int64
		for i := range b.rows {
			if full == 0 || b.rows[i].Time.Unix() > full {
				want = append(want, b.rows[i].Amount.Minor)
			}
		}
		got, err := serials(b, t0, s)
		require.Equal(t, got, slices.Compact(slices.Clone(got)), "seed %d: a row came twice", seed)
		if full != 0 {
			overflows++
			require.ErrorIs(t, err, bank.ErrStatementOverflow, "seed %d", seed)
			for _, w := range want {
				_, ok := slices.BinarySearch(got, w)
				require.True(t, ok, "seed %d: row %d is missing", seed, w)
			}

			continue
		}
		require.NoError(t, err, "seed %d", seed)
		require.Equal(t, want, got, "seed %d", seed)
		if len(b.requests) > 1 {
			cut++
		}
	}
	// The generator reaches both outcomes.
	assert.Greater(t, overflows, 20)
	assert.Greater(t, cut, 50)
}
