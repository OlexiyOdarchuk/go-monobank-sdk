package money_test

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func TestFromMajor_rounding(t *testing.T) {
	cases := []struct {
		major float64
		code  currency.Code
		want  int64
	}{
		// The float64 nearest to each of these is slightly below the half.
		{1.005, currency.UAH, 101},
		{-1.005, currency.UAH, -101},
		{0.145, currency.UAH, 15},
		{-0.145, currency.UAH, -15},
		{1.0005, currency.KWD, 1001},
		{-1.0005, currency.KWD, -1001},

		{0.005, currency.UAH, 1},
		{-0.005, currency.UAH, -1},
		{0.004, currency.UAH, 0},
		{-0.004, currency.UAH, 0},
		{0.0049999, currency.UAH, 0},
		{0.1 + 0.2, currency.UAH, 30},
		{0.5, currency.JPY, 1},
		{-0.5, currency.JPY, -1},
		{12.5, currency.JPY, 13},
		// The largest float64 below one half: adding 0.5 to it gives 1.
		{0.49999999999999994, currency.JPY, 0},
		{-0.49999999999999994, currency.JPY, 0},
		{0, currency.UAH, 0},
		{math.Copysign(0, -1), currency.UAH, 0},
		{math.SmallestNonzeroFloat64, currency.UAH, 0},
		{-math.SmallestNonzeroFloat64, currency.UAH, 0},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%v %s", c.major, c.code), func(t *testing.T) {
			assert.Equal(t, money.New(c.want, c.code), money.FromMajor(c.major, c.code))
		})
	}
}

func TestFromMajor_int64Boundaries(t *testing.T) {
	cases := []struct {
		major float64
		code  currency.Code
		want  int64
	}{
		// Whole values are exact, above 2^53 too.
		{1<<52 + 1, currency.JPY, 1<<52 + 1},
		{-(1<<52 + 1), currency.JPY, -(1<<52 + 1)},
		{1 << 60, currency.JPY, 1 << 60},
		{-(1 << 60), currency.JPY, -(1 << 60)},
		{1 << 50, currency.UAH, (1 << 50) * 100},
		{math.Nextafter(1<<63, 0), currency.JPY, math.MaxInt64 - 1023},
		{-(1 << 63), currency.JPY, math.MinInt64},

		// Out of range: saturates and keeps the sign.
		{1 << 63, currency.JPY, math.MaxInt64},
		{math.Nextafter(-(1 << 63), math.Inf(-1)), currency.JPY, math.MinInt64},
		{1e17, currency.UAH, math.MaxInt64},
		{-1e17, currency.UAH, math.MinInt64},
		{1e300, currency.UAH, math.MaxInt64},
		{-1e300, currency.UAH, math.MinInt64},
		{math.MaxFloat64, currency.KWD, math.MaxInt64},
		{-math.MaxFloat64, currency.KWD, math.MinInt64},
		{math.Inf(1), currency.UAH, math.MaxInt64},
		{math.Inf(-1), currency.UAH, math.MinInt64},
		{math.NaN(), currency.UAH, 0},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%v %s", c.major, c.code), func(t *testing.T) {
			assert.Equal(t, money.New(c.want, c.code), money.FromMajor(c.major, c.code))
		})
	}
}

func TestScale_decimalFactor(t *testing.T) {
	cases := []struct {
		minor  int64
		factor float64
		want   int64
	}{
		{100, 0.145, 15},
		{-100, 0.145, -15},
		{100, -0.145, -15},
		{-100, -0.145, 15},
		{100, 1.005, 101},
		{-100, 1.005, -101},
		{1000, 0.05, 50},
		{3, 0.5, 2},
		{-3, 0.5, -2},
		{0, 1.5, 0},
		{12345, 0, 0},
		{12345, math.Copysign(0, -1), 0},
		{12345, math.SmallestNonzeroFloat64, 0},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%d x %v", c.minor, c.factor), func(t *testing.T) {
			assert.Equal(t, money.New(c.want, currency.UAH), money.New(c.minor, currency.UAH).Scale(c.factor))
		})
	}
}

// bank.Rates.Convert divides by calling Scale(1/rate). A reciprocal is not
// exact in float64, and these halves must not round down because of it.
func TestScale_reciprocalRateHalves(t *testing.T) {
	// In float64, 49 * (1/98) is one ulp below 0.5.
	ninetyEight := 98.0
	assert.Equal(t, int64(1), money.New(49, currency.UAH).Scale(1/ninetyEight).Minor)
	assert.Equal(t, int64(-1), money.New(-49, currency.UAH).Scale(1/ninetyEight).Minor)

	// 1/0.3488 prints with only 15 significant digits.
	shortLooking := 0.3488
	for minor, want := range map[int64]int64{109: 313, 327: 938, 763: 2188, -109: -313} {
		assert.Equalf(t, want, money.New(minor, currency.UAH).Scale(1/shortLooking).Minor, "Scale(1/0.3488) of %d", minor)
	}

	rate := 42.0
	factor := 1 / rate
	for k := range int64(10_000) {
		minor := 42*k + 21 // exactly k + 0.5 after dividing by 42
		got := money.New(minor, currency.UAH).Scale(factor).Minor
		if got != k+1 {
			t.Fatalf("Scale(1/42) of %d = %d, want %d", minor, got, k+1)
		}
		if got := money.New(-minor, currency.UAH).Scale(factor).Minor; got != -(k + 1) {
			t.Fatalf("Scale(1/42) of %d = %d, want %d", -minor, got, -(k + 1))
		}
	}
}

func TestScale_int64Boundaries(t *testing.T) {
	third := 1.0 / 3
	cases := []struct {
		minor  int64
		factor float64
		want   int64
	}{
		// Above 2^53 the low digits survive.
		{1<<53 + 1, 1, 1<<53 + 1},
		{-(1<<53 + 1), 1, -(1<<53 + 1)},
		{123456789012345671, 0.5, 61728394506172836},
		{-123456789012345671, 0.5, -61728394506172836},
		{900000000000000000, third, 299999999999999970},
		{1<<52 + 1, 1, 1<<52 + 1},
		{1, 1 << 60, 1 << 60},
		{math.MaxInt64, 1, math.MaxInt64},
		{math.MinInt64, 1, math.MinInt64},
		{-math.MaxInt64, -1, math.MaxInt64},
		{math.MaxInt64, -1, -math.MaxInt64},
		{math.MaxInt64, 0.5, 1 << 62},
		{math.MinInt64, 0.5, -(1 << 62)},
		{math.MaxInt64, 0, 0},
		{math.MinInt64, 0, 0},

		// Out of range: saturates and keeps the sign.
		{math.MinInt64, -1, math.MaxInt64},
		{math.MaxInt64, 2, math.MaxInt64},
		{math.MaxInt64, -2, math.MinInt64},
		{math.MinInt64, 2, math.MinInt64},
		{math.MinInt64, -2, math.MaxInt64},
		{1, 1e300, math.MaxInt64},
		{-1, 1e300, math.MinInt64},
		{1, math.Inf(1), math.MaxInt64},
		{-1, math.Inf(1), math.MinInt64},
		{1, math.Inf(-1), math.MinInt64},
		{-1, math.Inf(-1), math.MaxInt64},
		{0, math.Inf(1), 0},
		{100, math.NaN(), 0},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%d x %v", c.minor, c.factor), func(t *testing.T) {
			assert.Equal(t, money.New(c.want, currency.UAH), money.New(c.minor, currency.UAH).Scale(c.factor))
		})
	}
}

func TestFromMajorChecked(t *testing.T) {
	ok := []struct {
		major float64
		code  currency.Code
		want  int64
	}{
		{42, currency.UAH, 4200},
		{1.005, currency.UAH, 101},
		{-1.005, currency.UAH, -101},
		{0, currency.UAH, 0},
		{math.Copysign(0, -1), currency.UAH, 0},
		{math.Nextafter(1<<63, 0), currency.JPY, math.MaxInt64 - 1023},
		{-(1 << 63), currency.JPY, math.MinInt64},
	}
	for _, c := range ok {
		m, err := money.FromMajorChecked(c.major, c.code)
		require.NoErrorf(t, err, "%v %s", c.major, c.code)
		assert.Equalf(t, money.New(c.want, c.code), m, "%v %s", c.major, c.code)
	}

	overflow := []struct {
		major float64
		code  currency.Code
	}{
		{1 << 63, currency.JPY},
		{math.Nextafter(-(1 << 63), math.Inf(-1)), currency.JPY},
		{1e17, currency.UAH},
		{-1e17, currency.UAH},
		{1e300, currency.UAH},
		{-1e300, currency.UAH},
		{math.Inf(1), currency.UAH},
		{math.Inf(-1), currency.UAH},
	}
	for _, c := range overflow {
		m, err := money.FromMajorChecked(c.major, c.code)
		require.ErrorIsf(t, err, money.ErrOverflow, "%v %s", c.major, c.code)
		assert.Zerof(t, m, "%v %s", c.major, c.code)
	}

	m, err := money.FromMajorChecked(math.NaN(), currency.UAH)
	require.Error(t, err)
	assert.NotErrorIs(t, err, money.ErrOverflow)
	assert.Zero(t, m)
}

func TestScaleChecked(t *testing.T) {
	ok := []struct {
		minor  int64
		factor float64
		want   int64
	}{
		{100, 0.145, 15},
		{4221, 1.0 / 42, 101},
		{math.MaxInt64, 1, math.MaxInt64},
		{math.MinInt64, 1, math.MinInt64},
		{math.MaxInt64, -1, -math.MaxInt64},
		{math.MinInt64, 0, 0},
		{0, 1e300, 0},
	}
	for _, c := range ok {
		m, err := money.New(c.minor, currency.USD).ScaleChecked(c.factor)
		require.NoErrorf(t, err, "%d x %v", c.minor, c.factor)
		assert.Equalf(t, money.New(c.want, currency.USD), m, "%d x %v", c.minor, c.factor)
	}

	overflow := []struct {
		minor  int64
		factor float64
	}{
		{math.MinInt64, -1},
		{math.MaxInt64, 1.000001},
		{math.MinInt64, 1.000001},
		{math.MaxInt64, -2},
		{1, 1e300},
		{-1, 1e300},
		{1, math.Inf(1)},
		{-1, math.Inf(-1)},
	}
	for _, c := range overflow {
		m, err := money.New(c.minor, currency.USD).ScaleChecked(c.factor)
		require.ErrorIsf(t, err, money.ErrOverflow, "%d x %v", c.minor, c.factor)
		assert.Zerof(t, m, "%d x %v", c.minor, c.factor)
	}

	undefined := []struct {
		minor  int64
		factor float64
	}{
		{100, math.NaN()},
		{0, math.NaN()},
		{0, math.Inf(1)},
		{0, math.Inf(-1)},
	}
	for _, c := range undefined {
		m, err := money.New(c.minor, currency.USD).ScaleChecked(c.factor)
		require.Errorf(t, err, "%d x %v", c.minor, c.factor)
		assert.NotErrorIsf(t, err, money.ErrOverflow, "%d x %v", c.minor, c.factor)
		assert.Zerof(t, m, "%d x %v", c.minor, c.factor)
	}
}

// roundedQuotient is num/den rounded half away from zero, for den > 0.
func roundedQuotient(num, den *big.Int) *big.Int {
	abs := new(big.Int).Abs(num)
	abs.Mul(abs, big.NewInt(2)).Add(abs, den)
	abs.Div(abs, new(big.Int).Mul(den, big.NewInt(2)))
	if num.Sign() < 0 {
		abs.Neg(abs)
	}

	return abs
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// The expected values come from the decimal digits, never from the float64.
func TestFromMajorChecked_matchesDecimal(t *testing.T) {
	rng := rand.New(rand.NewPCG(52, 2)) //nolint:gosec // fixed seed for a reproducible property test
	for _, code := range []currency.Code{currency.JPY, currency.UAH, currency.KWD} {
		for range 10_000 {
			digits := rng.Int64N(1_000_000_000_000_000) >> rng.IntN(50) // at most 15 digits
			if rng.IntN(2) == 0 {
				digits = -digits
			}
			places := rng.IntN(9)
			major, err := strconv.ParseFloat(fmt.Sprintf("%de-%d", digits, places), 64)
			require.NoError(t, err)

			num := new(big.Int).Mul(big.NewInt(digits), pow10(code.Decimals()))
			want := roundedQuotient(num, pow10(places))

			m, err := money.FromMajorChecked(major, code)
			if err != nil || m.Minor != want.Int64() {
				t.Fatalf("FromMajorChecked(%de-%d, %s) = %d, %v; want %s", digits, places, code, m.Minor, err, want)
			}
		}
	}
}

// The factor is a decimal fraction with at most 8 significant digits,
// and the amount covers the whole int64 range.
func TestScaleChecked_matchesDecimal(t *testing.T) {
	rng := rand.New(rand.NewPCG(52, 3)) //nolint:gosec // fixed seed for a reproducible property test
	for range 30_000 {
		minor := int64(rng.Uint64()) >> rng.IntN(64)
		digits := rng.Int64N(100_000_000) >> rng.IntN(27)
		if rng.IntN(2) == 0 {
			digits = -digits
		}
		places := rng.IntN(9)
		factor, err := strconv.ParseFloat(fmt.Sprintf("%de-%d", digits, places), 64)
		require.NoError(t, err)

		want := roundedQuotient(new(big.Int).Mul(big.NewInt(minor), big.NewInt(digits)), pow10(places))

		m, err := money.New(minor, currency.UAH).ScaleChecked(factor)
		switch {
		case want.IsInt64() && (err != nil || m.Minor != want.Int64()):
			t.Fatalf("ScaleChecked: %d x %de-%d = %d, %v; want %s", minor, digits, places, m.Minor, err, want)
		case !want.IsInt64() && !errors.Is(err, money.ErrOverflow):
			t.Fatalf("ScaleChecked: %d x %de-%d = %d, %v; want ErrOverflow (exact value %s)", minor, digits, places, m.Minor, err, want)
		}
	}
}
