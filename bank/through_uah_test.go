package bank

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func inUAH(code currency.Code, buy, sell, cross float64) Rate {
	return Rate{CurrencyCodeA: int(code), CurrencyCodeB: int(currency.UAH), RateBuy: buy, RateSell: sell, RateCross: cross}
}

// The bank buys the first currency for hryvnias and sells the second one
// for them. The expected values are that arithmetic done by hand.
func TestConvert_throughUAH(t *testing.T) {
	const gbp, usd, jpy, huf = currency.GBP, currency.USD, currency.JPY, currency.Code(348)
	usdRow, gbpRow := inUAH(usd, 41.5, 42, 0), inUAH(gbp, 0, 0, 50)
	for name, tc := range map[string]struct {
		rates Rates
		in    money.Money
		to    currency.Code
		want  int64
	}{
		// 84 * 50 / 42
		"cross, then sell": {Rates{usdRow, gbpRow}, money.New(8400, gbp), usd, 10000},
		// 100 * 41.5 / 50
		"buy, then cross": {Rates{usdRow, gbpRow}, money.New(10000, usd), gbp, 8300},
		// 1 * 0.285 / 0.19 = 1.5; by whole kopiykas it would be 29 / 0.19 = 153.
		"rounded once": {Rates{inUAH(jpy, 0, 0, 0.285), inUAH(huf, 0, 0, 0.19)}, money.New(1, jpy), huf, 150},
		// 1 * 0.285 / 0.2 = 1.425
		"half, away from zero":     {Rates{inUAH(jpy, 0, 0, 0.285), inUAH(huf, 0, 0, 0.2)}, money.New(1, jpy), huf, 143},
		"negative half":            {Rates{inUAH(jpy, 0, 0, 0.285), inUAH(huf, 0, 0, 0.2)}, money.New(-1, jpy), huf, -143},
		"the UAH amount is larger": {Rates{gbpRow, inUAH(usd, 0, 100, 0)}, money.New(9e18, gbp), usd, 45e17},
		// 100 * 1.25
		"a row of the pair wins":           {Rates{usdRow, gbpRow, {CurrencyCodeA: int(gbp), CurrencyCodeB: int(usd), RateCross: 1.25}}, money.New(10000, gbp), usd, 12500},
		"a row of the pair without a rate": {Rates{{CurrencyCodeA: int(gbp), CurrencyCodeB: int(usd)}, usdRow, gbpRow}, money.New(8400, gbp), usd, 10000},
		// The hryvnia as the first currency of a row: 100 / 0.02 / 42 = 119.0476...
		"UAH first in a row": {Rates{{CurrencyCodeA: int(currency.UAH), CurrencyCodeB: int(gbp), RateSell: 0.02}, usdRow}, money.New(10000, gbp), usd, 11905},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.rates.Convert(tc.in, tc.to)
			require.NoError(t, err)
			assert.Equal(t, money.New(tc.want, tc.to), got)
		})
	}
}

func TestConvert_throughUAHErrors(t *testing.T) {
	const gbp, usd, uah = currency.GBP, currency.USD, currency.UAH
	usdRow, gbpRow := inUAH(usd, 41.5, 42, 0), inUAH(gbp, 0, 0, 50)
	noDirect := []error{ErrNoRate}
	for name, tc := range map[string]struct {
		rates Rates
		in    money.Money
		to    currency.Code
		is    []error
		not   []error
	}{
		"no first leg":     {Rates{usdRow}, money.New(100, gbp), usd, noDirect, nil},
		"no second leg":    {Rates{gbpRow}, money.New(100, gbp), usd, noDirect, nil},
		"to UAH, no row":   {Rates{usdRow}, money.New(100, gbp), uah, noDirect, nil},
		"from UAH, no row": {Rates{usdRow}, money.New(100, uah), gbp, noDirect, nil},
		"overflow":         {Rates{gbpRow, usdRow}, money.New(math.MaxInt64, gbp), usd, []error{money.ErrOverflow}, noDirect},
		"negative overflow": {Rates{gbpRow, usdRow}, money.New(math.MinInt64, gbp), usd,
			[]error{money.ErrOverflow}, noDirect},
		"negative second rate": {Rates{gbpRow, inUAH(usd, 41, -42, 0)}, money.New(100, gbp), usd, nil, []error{ErrNoRate, money.ErrOverflow}},
		"infinite first rate":  {Rates{inUAH(gbp, math.Inf(1), 0, 0), usdRow}, money.New(100, gbp), usd, nil, []error{ErrNoRate, money.ErrOverflow}},
		// Code 0 is an unknown currency, also when a row lacks a code.
		"unknown currency, row without a code": {Rates{inUAH(0, 5, 5, 0), usdRow}, money.New(100, 0), usd, noDirect, nil},
		"unknown currency, UAH":                {Rates{inUAH(0, 5, 5, 0)}, money.New(100, 0), uah, noDirect, nil},
		"unknown target, row without a code":   {Rates{inUAH(0, 5, 5, 0), usdRow}, money.New(100, usd), 0, noDirect, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := tc.rates.Convert(tc.in, tc.to)
			require.Error(t, err)
			for _, e := range tc.is {
				assert.ErrorIs(t, err, e)
			}
			for _, e := range tc.not {
				assert.NotErrorIs(t, err, e)
			}
			assert.Zero(t, got)
		})
	}
}

func TestRates_Pair(t *testing.T) {
	rates := Rates{inUAH(currency.EUR, 0, 0, 45), inUAH(currency.USD, 41.5, 42, 0), inUAH(currency.USD, 1, 1, 0)}

	r, ok := rates.Pair(currency.USD, currency.UAH)
	require.True(t, ok)
	assert.InDelta(t, 41.5, r.RateBuy, 0, "the first row of the pair")
	assert.Same(t, &rates[1], r)

	for _, pair := range [][2]currency.Code{{currency.UAH, currency.USD}, {currency.GBP, currency.UAH}, {currency.USD, currency.EUR}} {
		r, ok = rates.Pair(pair[0], pair[1])
		assert.False(t, ok, pair)
		assert.Nil(t, r)
	}
}
