package bank

import (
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

// Стандартний набір курсів — USD/UAH (buy/sell) і EUR/UAH (тільки cross).
var testRates = Rates{
	{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 40.0, RateSell: 42.0},
	{CurrencyCodeA: 978, CurrencyCodeB: 980, RateCross: 45.0},
}

func TestConvert_sameCurrency(t *testing.T) {
	m := money.New(1000, currency.UAH)
	out, err := testRates.Convert(m, currency.UAH)
	require.NoError(t, err)
	assert.Equal(t, m, out)
}

func TestConvert_UAHToUSD_usesSell(t *testing.T) {
	// 4200 копійок (42 грн) / 42 = 100 центів (1 USD).
	out, err := testRates.Convert(money.New(4200, currency.UAH), currency.USD)
	require.NoError(t, err)
	assert.Equal(t, currency.USD, out.Code)
	assert.Equal(t, int64(100), out.Minor)
}

func TestConvert_USDToUAH_usesBuy(t *testing.T) {
	// 100 центів (1 USD) × 40 = 4000 копійок (40 грн).
	out, err := testRates.Convert(money.New(100, currency.USD), currency.UAH)
	require.NoError(t, err)
	assert.Equal(t, currency.UAH, out.Code)
	assert.Equal(t, int64(4000), out.Minor)
}

func TestConvert_EURToUAH_usesCross(t *testing.T) {
	// 100 центів (1 EUR) × 45 = 4500 копійок (RateCross fallback).
	out, err := testRates.Convert(money.New(100, currency.EUR), currency.UAH)
	require.NoError(t, err)
	assert.Equal(t, int64(4500), out.Minor)
}

func TestConvert_UAHToEUR_usesCross(t *testing.T) {
	// 4500 копійок / 45 = 100 центів EUR.
	out, err := testRates.Convert(money.New(4500, currency.UAH), currency.EUR)
	require.NoError(t, err)
	assert.Equal(t, int64(100), out.Minor)
}

func TestConvert_unknownPair(t *testing.T) {
	_, err := testRates.Convert(money.New(100, currency.GBP), currency.PLN)
	assert.ErrorIs(t, err, ErrNoRate)
}

func TestConvert_skipsZeroRateRow(t *testing.T) {
	// Перший рядок із нульовими курсами має бути пропущений, другий — використаний.
	rates := Rates{
		{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 0, RateSell: 0, RateCross: 0},
		{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 40, RateSell: 42},
	}
	out, err := rates.Convert(money.New(4200, currency.UAH), currency.USD)
	require.NoError(t, err)
	assert.Equal(t, int64(100), out.Minor)
}

// Table-test that asserts the buy/sell semantics in both directions
// using realistic Mono quotes. The mapping the bank uses (and the
// SDK matches):
//
//   - Customer SELLS A (gives A, receives B): bank "buys" A → RateBuy
//   - Customer BUYS  A (gives B, receives A): bank "sells" A → RateSell
//
// Direct (A → B) multiplies by the chosen rate; reverse (B → A)
// divides. The bid/ask spread means RateBuy < RateSell.
func TestConvert_buySellSemantics(t *testing.T) {
	// Realistic May 2026 Mono pair: USD bought at 41.50, sold at 42.00.
	rates := Rates{
		{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 41.50, RateSell: 42.00},
	}

	cases := []struct {
		name   string
		amount money.Money
		to     currency.Code
		want   int64
	}{
		// Customer brings 100 USD, exchanges for UAH → bank buys USD
		// at 41.50 → 100 * 41.50 = 4150 UAH = 415000 kopecks.
		{"USD→UAH uses RateBuy", money.New(10000, currency.USD), currency.UAH, 415000},
		// Customer brings UAH, wants USD → bank sells USD at 42.00 →
		// 4200 kop / 42.00 = 100 cents.
		{"UAH→USD uses RateSell", money.New(4200, currency.UAH), currency.USD, 100},
		// Smaller round: 1 USD → 41.50 UAH = 4150 kopecks.
		{"USD→UAH small amount", money.New(100, currency.USD), currency.UAH, 4150},
		// 42 UAH → 1 USD = 100 cents.
		{"UAH→USD round trip", money.New(4200, currency.UAH), currency.USD, 100},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := rates.Convert(c.amount, c.to)
			require.NoError(t, err)
			assert.Equal(t, c.to, out.Code)
			assert.Equal(t, c.want, out.Minor)
		})
	}
}

func TestConvert_rounding(t *testing.T) {
	// 1 USD = 42.5 UAH. 100 центів → 4250 копійок (точно).
	rates := Rates{
		{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 42.5, RateSell: 42.5},
	}
	out, err := rates.Convert(money.New(100, currency.USD), currency.UAH)
	require.NoError(t, err)
	assert.Equal(t, int64(4250), out.Minor)

	// Зворотне: 100 копійок UAH / 42.5 ≈ 2.353 цента → 2 цента (округлення half away from zero).
	out, err = rates.Convert(money.New(100, currency.UAH), currency.USD)
	require.NoError(t, err)
	assert.Equal(t, int64(2), out.Minor)
}

func crossRate(a, b currency.Code, rate float64) Rates {
	return Rates{{CurrencyCodeA: int(a), CurrencyCodeB: int(b), RateCross: rate}}
}

func TestConvert_divideRoundsHalvesAwayFromZero(t *testing.T) {
	// Every quotient here is exactly a half. A product with the float64
	// nearest to 1/rate comes out just below it.
	cases := []struct {
		rate        float64
		minor, want int64
	}{
		{41.52, 519, 13},
		{41.52, -519, -13},
		{40.24, 503, 13},
		{40.56, 507, 13},
		{40.64, 508, 13},
		{41.28, 516, 13},
		{0.1216, 114, 938},
		{0.1216, -114, -938},
		{0.1312, 41, 313},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%d at %v", c.minor, c.rate), func(t *testing.T) {
			rates := Rates{{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: c.rate - 0.01, RateSell: c.rate}}
			out, err := rates.Convert(money.New(c.minor, currency.UAH), currency.USD)
			require.NoError(t, err)
			assert.Equal(t, money.New(c.want, currency.USD), out)
		})
	}
}

func TestConvert_multiplyRoundsHalvesAwayFromZero(t *testing.T) {
	cases := []struct {
		rate        float64
		minor, want int64
	}{
		{41.5, 101, 4192},
		{41.5, -101, -4192},
		{1.005, 100, 101},
		{0.145, -100, -15},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%d at %v", c.minor, c.rate), func(t *testing.T) {
			rates := Rates{{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: c.rate, RateSell: c.rate + 1}}
			out, err := rates.Convert(money.New(c.minor, currency.USD), currency.UAH)
			require.NoError(t, err)
			assert.Equal(t, money.New(c.want, currency.UAH), out)
		})
	}
}

func TestConvert_minorUnits(t *testing.T) {
	dinar := Rates{{CurrencyCodeA: 414, CurrencyCodeB: 980, RateBuy: 135.5, RateSell: 136.5}}
	cases := []struct {
		name     string
		rates    Rates
		in, want money.Money
	}{
		{"JPY to UAH", crossRate(currency.JPY, currency.UAH, 0.2766), money.New(1000, currency.JPY), money.New(27660, currency.UAH)},
		{"UAH to JPY", crossRate(currency.JPY, currency.UAH, 0.2766), money.New(27660, currency.UAH), money.New(1000, currency.JPY)},
		{"KWD to UAH", dinar, money.New(1000, currency.KWD), money.New(13550, currency.UAH)},
		{"UAH to KWD", dinar, money.New(13650, currency.UAH), money.New(1000, currency.KWD)},
		{"KRW to UAH", crossRate(currency.KRW, currency.UAH, 0.03), money.New(100000, currency.KRW), money.New(300000, currency.UAH)},
		{"UAH to KRW", crossRate(currency.KRW, currency.UAH, 0.03), money.New(300000, currency.UAH), money.New(100000, currency.KRW)},
		{"BHD to USD", crossRate(currency.BHD, currency.USD, 2.65), money.New(1000, currency.BHD), money.New(265, currency.USD)},
		{"USD to BHD", crossRate(currency.BHD, currency.USD, 2.65), money.New(265, currency.USD), money.New(1000, currency.BHD)},
		{"JPY to KWD", crossRate(currency.JPY, currency.KWD, 0.002), money.New(1000, currency.JPY), money.New(2000, currency.KWD)},
		{"KWD to JPY", crossRate(currency.JPY, currency.KWD, 0.002), money.New(2000, currency.KWD), money.New(1000, currency.JPY)},
		{"JPY to KRW", crossRate(currency.JPY, currency.KRW, 9.5), money.New(3, currency.JPY), money.New(29, currency.KRW)},
		{"half a yen", crossRate(currency.JPY, currency.UAH, 1), money.New(150, currency.UAH), money.New(2, currency.JPY)},
		{"minus half a yen", crossRate(currency.JPY, currency.UAH, 1), money.New(-150, currency.UAH), money.New(-2, currency.JPY)},
		{"less than half a yen", crossRate(currency.JPY, currency.UAH, 1), money.New(-49, currency.UAH), money.New(0, currency.JPY)},
		{"half a kopeck", crossRate(currency.KWD, currency.UAH, 1), money.New(5, currency.KWD), money.New(1, currency.UAH)},
		{"minus half a kopeck", crossRate(currency.KWD, currency.UAH, 1), money.New(-5, currency.KWD), money.New(-1, currency.UAH)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := c.rates.Convert(c.in, c.want.Code)
			require.NoError(t, err)
			assert.Equal(t, c.want, out)
		})
	}
}

func TestConvert_int64Boundaries(t *testing.T) {
	const usd, uah, jpy = currency.USD, currency.UAH, currency.JPY
	cases := []struct {
		name     string
		rates    Rates
		in       money.Money
		to       currency.Code
		want     int64
		overflow bool
	}{
		{name: "max at rate 1", rates: crossRate(usd, uah, 1), in: money.New(math.MaxInt64, usd), to: uah, want: math.MaxInt64},
		{name: "min at rate 1", rates: crossRate(usd, uah, 1), in: money.New(math.MinInt64, usd), to: uah, want: math.MinInt64},
		{name: "max times 41.5", rates: crossRate(usd, uah, 41.5), in: money.New(math.MaxInt64, usd), to: uah, overflow: true},
		{name: "min times 41.5", rates: crossRate(usd, uah, 41.5), in: money.New(math.MinInt64, usd), to: uah, overflow: true},
		{name: "max divided by 3", rates: crossRate(usd, uah, 3), in: money.New(math.MaxInt64, uah), to: usd, want: 3074457345618258602},
		{name: "min divided by 3", rates: crossRate(usd, uah, 3), in: money.New(math.MinInt64, uah), to: usd, want: -3074457345618258603},
		{name: "max divided by 0.5", rates: crossRate(usd, uah, 0.5), in: money.New(math.MaxInt64, uah), to: usd, overflow: true},
		{name: "min divided by 0.5", rates: crossRate(usd, uah, 0.5), in: money.New(math.MinInt64, uah), to: usd, overflow: true},
		{name: "max yen to kopecks", rates: crossRate(jpy, uah, 1), in: money.New(math.MaxInt64, jpy), to: uah, overflow: true},
		{name: "min yen to kopecks", rates: crossRate(jpy, uah, 1), in: money.New(math.MinInt64, jpy), to: uah, overflow: true},
		{name: "max kopecks to yen", rates: crossRate(jpy, uah, 1), in: money.New(math.MaxInt64, uah), to: jpy, want: 92233720368547758},
		{name: "min kopecks to yen", rates: crossRate(jpy, uah, 1), in: money.New(math.MinInt64, uah), to: jpy, want: -92233720368547758},
		{name: "tiny rate", rates: crossRate(usd, uah, 1e-300), in: money.New(1, uah), to: usd, overflow: true},
		{name: "huge rate", rates: crossRate(usd, uah, 1e300), in: money.New(math.MaxInt64, uah), to: usd},
		{name: "zero amount", rates: crossRate(usd, uah, 1e-300), in: money.New(0, uah), to: usd},
		{name: "rounds to zero from below", rates: crossRate(usd, uah, 41.52), in: money.New(-1, uah), to: usd},
		{name: "extra digits", rates: crossRate(usd, uah, 41.523456789), in: money.New(1_000_000_000, usd), to: uah, want: 41_523_456_789},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := c.rates.Convert(c.in, c.to)
			if c.overflow {
				require.ErrorIs(t, err, money.ErrOverflow)
				assert.Zero(t, out)

				return
			}
			require.NoError(t, err)
			assert.Equal(t, money.New(c.want, c.to), out)
		})
	}
}

func TestConvert_nonFiniteRate(t *testing.T) {
	for _, rate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		rates := crossRate(currency.USD, currency.UAH, rate)
		for _, pair := range [][2]currency.Code{{currency.USD, currency.UAH}, {currency.UAH, currency.USD}} {
			out, err := rates.Convert(money.New(100, pair[0]), pair[1])
			require.Errorf(t, err, "rate %v, %s to %s", rate, pair[0], pair[1])
			assert.NotErrorIs(t, err, ErrNoRate)
			assert.NotErrorIs(t, err, money.ErrOverflow)
			assert.Zero(t, out)
		}
	}
}

func TestConvert_negativeRate(t *testing.T) {
	const usd, uah = currency.USD, currency.UAH
	cases := []struct {
		name  string
		rates Rates
		in    money.Money
		to    currency.Code
	}{
		{"buy", Rates{{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: -41.5, RateSell: 42}}, money.New(100, usd), uah},
		{"sell", Rates{{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 41.5, RateSell: -42}}, money.New(4200, uah), usd},
		{"cross, multiply", crossRate(usd, uah, -41.5), money.New(100, usd), uah},
		{"cross, divide", crossRate(usd, uah, -41.5), money.New(4150, uah), usd},
		{"negative amount", crossRate(usd, uah, -41.5), money.New(-100, usd), uah},
		{"zero amount", crossRate(usd, uah, -41.5), money.New(0, usd), uah},
		{"max amount", crossRate(usd, uah, -1), money.New(math.MaxInt64, usd), uah},
		{"min amount", crossRate(usd, uah, -1), money.New(math.MinInt64, usd), uah},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := c.rates.Convert(c.in, c.to)
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrNoRate)
			assert.NotErrorIs(t, err, money.ErrOverflow)
			assert.Zero(t, out)
		})
	}
}

func TestConvert_emptyInput(t *testing.T) {
	_, err := Rates(nil).Convert(money.New(100, currency.USD), currency.UAH)
	require.ErrorIs(t, err, ErrNoRate)

	_, err = testRates.Convert(money.Money{}, currency.UAH)
	require.ErrorIs(t, err, ErrNoRate)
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

// The expected value comes from the integers the rate is written with,
// never from the float64.
func TestConvert_matchesExactArithmetic(t *testing.T) {
	rng := rand.New(rand.NewPCG(52, 4)) //nolint:gosec // fixed seed for a reproducible property test
	pairs := [][2]currency.Code{
		{currency.USD, currency.UAH},
		{currency.JPY, currency.UAH},
		{currency.KWD, currency.UAH},
		{currency.BHD, currency.USD},
		{currency.JPY, currency.KRW},
		{currency.JPY, currency.KWD},
	}
	for range 30_000 {
		pair := pairs[rng.IntN(len(pairs))]
		from, to := pair[0], pair[1]

		k := 1 + rng.Int64N(1_000_000)
		rate, err := strconv.ParseFloat(fmt.Sprintf("%de-4", k), 64)
		require.NoError(t, err)

		num, den := big.NewInt(k), big.NewInt(10_000)
		if rng.IntN(2) == 0 {
			from, to = to, from
			num, den = den, num
		}
		minor := int64(rng.Uint64()) >> rng.IntN(64)
		num.Mul(num, big.NewInt(minor)).Mul(num, big.NewInt(to.MinorPerMajor()))
		den.Mul(den, big.NewInt(from.MinorPerMajor()))
		want := roundedQuotient(num, den)

		out, err := crossRate(pair[0], pair[1], rate).Convert(money.New(minor, from), to)
		if want.IsInt64() {
			require.NoErrorf(t, err, "%d %s to %s at %v", minor, from, to, rate)
			require.Equalf(t, want.Int64(), out.Minor, "%d %s to %s at %v", minor, from, to, rate)
		} else {
			require.ErrorIsf(t, err, money.ErrOverflow, "%d %s to %s at %v, exact %s", minor, from, to, rate, want)
		}
	}
}
