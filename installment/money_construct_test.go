package installment_test

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

func TestMoneyFromMajor_rounding(t *testing.T) {
	cases := []struct {
		major float64
		want  int64
	}{
		// The float64 nearest to each of these is slightly below the half.
		{1.005, 101},
		{-1.005, -101},
		{0.285, 29},
		{-0.285, -29},
		{1.015, 102},
		{-1.015, -102},
		{10.075, 1008},
		{-10.075, -1008},

		{2.675, 268},
		{-2.675, -268},
		{0.005, 1},
		{-0.005, -1},
		{0.004, 0},
		{-0.004, 0},
		{0.0049999, 0},
		{0.1 + 0.2, 30},
		{2499.99, 249999},
		{-2499.99, -249999},
		{0, 0},
		{math.Copysign(0, -1), 0},
		// Printed by strconv in exponent notation.
		{1e-7, 0},
		{-1e-7, 0},
		{1.25e7, 1250000000},
		{math.SmallestNonzeroFloat64, 0},
		{-math.SmallestNonzeroFloat64, 0},
		{math.NaN(), 0},
		{math.Inf(1), 0},
		{math.Inf(-1), 0},
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.major), func(t *testing.T) {
			assert.Equal(t, c.want, installment.MoneyFromMajor(c.major).Kopecks)
		})
	}
}

func TestMoneyFromMajor_everyHalfKopeck(t *testing.T) {
	check := func(kopecks int64) {
		t.Helper()
		major, err := strconv.ParseFloat(fmt.Sprintf("%d.%02d5", kopecks/100, kopecks%100), 64)
		require.NoError(t, err)
		if got := installment.MoneyFromMajor(major).Kopecks; got != kopecks+1 {
			t.Fatalf("MoneyFromMajor(%v) = %d kopecks, want %d", major, got, kopecks+1)
		}
		if got := installment.MoneyFromMajor(-major).Kopecks; got != -(kopecks + 1) {
			t.Fatalf("MoneyFromMajor(%v) = %d kopecks, want %d", -major, got, -(kopecks + 1))
		}
	}
	for kopecks := range int64(5000) {
		check(kopecks)
	}
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // reproducible test input
	for range 5000 {
		check(rng.Int64N(100_000_000_000))
	}
}

func TestMoneyFromMajor_int64Boundaries(t *testing.T) {
	// The largest float64 whose kopecks fit in int64.
	const largest = 92233720368547744
	cases := []struct {
		major float64
		want  int64
	}{
		{largest, largest * 100},
		{-largest, -largest * 100},
		{math.Nextafter(largest, math.Inf(1)), math.MaxInt64},
		{math.Nextafter(-largest, math.Inf(-1)), math.MinInt64},
		{1e17, math.MaxInt64},
		{-1e17, math.MinInt64},
		{1e300, math.MaxInt64},
		{-1e300, math.MinInt64},
		{math.MaxFloat64, math.MaxInt64},
		{-math.MaxFloat64, math.MinInt64},
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.major), func(t *testing.T) {
			assert.Equal(t, c.want, installment.MoneyFromMajor(c.major).Kopecks)
		})
	}
}

func TestMoney_formatsEveryInt64(t *testing.T) {
	cases := []struct {
		kopecks int64
		want    string
	}{
		{0, "0.00"},
		{1, "0.01"},
		{-1, "-0.01"},
		{-99, "-0.99"},
		{-100, "-1.00"},
		{math.MaxInt64, "92233720368547758.07"},
		{-math.MaxInt64, "-92233720368547758.07"},
		{math.MinInt64, "-92233720368547758.08"},
	}
	for _, c := range cases {
		t.Run(c.want, func(t *testing.T) {
			m := installment.MoneyFromKopecks(c.kopecks)
			assert.Equal(t, c.want, m.String())

			out, err := json.Marshal(m)
			require.NoError(t, err)
			assert.Equal(t, c.want, string(out))

			var back installment.Money
			require.NoError(t, json.Unmarshal(out, &back))
			assert.Equal(t, m, back)
		})
	}
}

func TestMoneyFromMajor_saturatedValueMarshals(t *testing.T) {
	out, err := json.Marshal(installment.MoneyFromMajor(-1e300))
	require.NoError(t, err)
	assert.Equal(t, "-92233720368547758.08", string(out))
}

func TestNewMoney_int64Boundaries(t *testing.T) {
	const maxHryvnia = math.MaxInt64 / 100 // 92233720368547758, and 7 kopecks
	cases := []struct {
		hryvnia, kopecks int64
		want             int64
	}{
		{0, 0, 0},
		{2499, 99, 249999},
		{maxHryvnia, 7, math.MaxInt64},
		{maxHryvnia, 8, math.MaxInt64},
		{maxHryvnia + 1, 0, math.MaxInt64},
		{math.MaxInt64, 0, math.MaxInt64},
		{math.MaxInt64, math.MaxInt64, math.MaxInt64},
		{-maxHryvnia, -8, math.MinInt64},
		{-maxHryvnia, -9, math.MinInt64},
		{-maxHryvnia - 1, 0, math.MinInt64},
		{math.MinInt64, 0, math.MinInt64},
		{math.MinInt64, math.MinInt64, math.MinInt64},
		// Only the sum has to fit, not hryvnia*100 on its own.
		{maxHryvnia + 1, -93, math.MaxInt64},
		{-maxHryvnia - 1, 92, math.MinInt64},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%d,%d", c.hryvnia, c.kopecks), func(t *testing.T) {
			assert.Equal(t, c.want, installment.NewMoney(c.hryvnia, c.kopecks).Kopecks)
		})
	}
}

// NewMoney has no error result, so kopecks outside 0..99 are added as
// they are. This pins what existing callers get.
func TestNewMoney_kopecksAreNotChecked(t *testing.T) {
	assert.Equal(t, int64(250), installment.NewMoney(1, 150).Kopecks)
	assert.Equal(t, int64(50), installment.NewMoney(1, -50).Kopecks)
	assert.Equal(t, int64(-150), installment.NewMoney(-1, -50).Kopecks)
}
