package bank

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

const zeroSecond = 1_700_000_000

func rowOf(id string, amount int64) Transaction {
	return Transaction{ID: id, Time: epoch.NewSeconds(time.Unix(zeroSecond, 0)), Amount: money.Money{Minor: amount}}
}

// amountsAgain gives the first rows at the end of a full page, then the second page,
// and returns the amounts that the walk gives of that second.
func amountsAgain(t *testing.T, first, second []Transaction) (out []int64) {
	t.Helper()
	full := make(Transactions, 0, StatementMaxRows)
	for len(full) < StatementMaxRows-len(first) {
		full = append(full, Transaction{ID: "newer", Time: epoch.NewSeconds(time.Unix(zeroSecond+1, 0))})
	}
	pages := []Transactions{append(full, first...), second}
	_, err := DrainWindow(time.Unix(zeroSecond-10, 0), time.Unix(zeroSecond+10, 0),
		func(time.Time, time.Time) (Transactions, error) {
			page := pages[0]
			pages = pages[1:]

			return page, nil
		}, func(tx Transaction) bool {
			if tx.Time.Unix() == zeroSecond {
				out = append(out, tx.Amount.Minor)
			}

			return true
		})
	require.NoError(t, err)

	return out
}

// The bank may show a hold with 0, or end it so: the same id and second is the
// same row then. No new row is taken for one that was given.
func TestDrainWindow_zeroAmount(t *testing.T) {
	for name, tc := range map[string]struct{ first, second, want []int64 }{
		"a debit became 0":              {[]int64{-100}, []int64{0}, []int64{-100}},
		"a credit became 0":             {[]int64{100}, []int64{0}, []int64{100}},
		"0 became a debit":              {[]int64{0}, []int64{-100}, []int64{0}},
		"0 became a credit":             {[]int64{0}, []int64{100}, []int64{0}},
		"a debit is no credit":          {[]int64{-100}, []int64{90}, []int64{-100, 90}},
		"both changed, 0 for one":       {[]int64{-100, 0}, []int64{-90, 50}, []int64{-100, 0}},
		"one given, two that may be it": {[]int64{-100}, []int64{0, -90}, []int64{-100, 0, -90}},
		"only the 0 may be it":          {[]int64{-100}, []int64{0, 90}, []int64{-100, 90}},
		"two given, both 0":             {[]int64{-100, 100}, []int64{0, 0}, []int64{-100, 100}},
		"two given, three found":        {[]int64{-100, 100}, []int64{0, 0, 0}, []int64{-100, 100, 0, 0, 0}},
		"an equal row goes first":       {[]int64{-100}, []int64{0, -100}, []int64{-100, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			rows := func(amounts []int64) (out []Transaction) {
				for _, a := range amounts {
					out = append(out, rowOf("X", a))
				}

				return out
			}
			assert.Equal(t, tc.want, amountsAgain(t, rows(tc.first), rows(tc.second)))
		})
	}
	assert.Equal(t, []int64{-100, 0}, amountsAgain(t, []Transaction{rowOf("X", -100)}, []Transaction{rowOf("Y", 0)}), "another id")
	assert.Equal(t, []int64{-100, 0}, amountsAgain(t, []Transaction{rowOf("", -100)}, []Transaction{rowOf("", 0)}), "no id")
}

// pairs against a search through every way to find the given rows again.
func TestSignsPairsProperty(t *testing.T) {
	var most func(found, given []int) int
	most = func(found, given []int) int {
		if len(given) == 0 {
			return 0
		}
		best := most(found, given[1:])
		for i, f := range found {
			if f == given[0] || f == 0 || given[0] == 0 {
				rest := append(append([]int{}, found[:i]...), found[i+1:]...)
				best = max(best, 1+most(rest, given[1:]))
			}
		}

		return best
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		var counts [2]signs
		var rows [2][]int
		for side := range counts {
			for range rnd.IntN(6) {
				sign := rnd.IntN(3) - 1
				counts[side] = counts[side].plus(int64(sign), 1)
				rows[side] = append(rows[side], sign)
			}
		}
		require.Equal(t, most(rows[0], rows[1]), counts[0].pairs(counts[1]), "%v", rows)
	}
}
