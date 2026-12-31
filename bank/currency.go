package bank

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// Rate is one row from /bank/currency: an exchange rate between two
// currencies. CurrencyCodeA and CurrencyCodeB are ISO 4217 numeric
// codes.
//
// RateSell and RateBuy are the sell and buy rates (two-way exchange).
// RateCross is the cross rate (used when no direct quote is
// available). When a pair only has RateCross, RateSell and RateBuy
// are 0.
//
// The name Rate (rather than Currency) was chosen to avoid confusion
// with [currency.Code] (the typed ISO 4217 numeric).
type Rate struct {
	CurrencyCodeA int           `json:"currencyCodeA"`
	CurrencyCodeB int           `json:"currencyCodeB"`
	Date          epoch.Seconds `json:"date"`
	RateSell      float64       `json:"rateSell"`
	RateBuy       float64       `json:"rateBuy"`
	RateCross     float64       `json:"rateCross"`
}

// UnmarshalJSON decodes Rate. A null date leaves Date zero, as an absent
// one does; epoch.Seconds alone would fail on it. A currency code may also be
// text, with its digits or its letters. One that is neither 0 nor 1 to 999 is
// an error.
func (r *Rate) UnmarshalJSON(data []byte) error {
	type raw Rate
	var aux struct {
		raw
		// Shallower than raw.Date, so encoding/json fills this one: null
		// leaves the pointer nil and never reaches epoch.Seconds.
		Date          *epoch.Seconds `json:"date"`
		CurrencyCodeA ccy.CodeOrText `json:"currencyCodeA"`
		CurrencyCodeB ccy.CodeOrText `json:"currencyCodeB"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*r = Rate(aux.raw)
	r.CurrencyCodeA, r.CurrencyCodeB = int(aux.CurrencyCodeA), int(aux.CurrencyCodeB)
	if aux.Date != nil {
		r.Date = *aux.Date
	}

	return nil
}

// Rates is a slice of [Rate].
type Rates []Rate

// Pair returns the first row that gives the price of a in b
// (CurrencyCodeA is a, CurrencyCodeB is b). ok=false when there is none;
// the opposite direction is not looked up. The bank quotes most currencies
// in hryvnias, so ask for Pair(currency.USD, currency.UAH). A rate the row
// does not have is 0. The pointer aliases the slice element.
func (rs Rates) Pair(a, b currency.Code) (*Rate, bool) {
	for i := range rs {
		if currency.Code(rs[i].CurrencyCodeA) == a && currency.Code(rs[i].CurrencyCodeB) == b {
			return &rs[i], true
		}
	}

	return nil, false
}

// ErrNoRate indicates that the list has no rate for the given pair:
// neither direct nor reverse, nor one for each currency in hryvnias.
var ErrNoRate = errors.New("bank: no rate for the requested currency pair")

// Convert converts amount into the to currency using the rates in
// this snapshot. If amount.Code == to, returns amount unchanged, also when
// both are 0.
//
// Rate selection rules:
//
//   - Find a row that contains the pair (amount.Code, to) in either
//     direction.
//   - If amount.Code == CurrencyCodeA and to == CurrencyCodeB:
//     you are selling A for B → use RateBuy (the bank buys A); the
//     amount is multiplied.
//   - If amount.Code == CurrencyCodeB and to == CurrencyCodeA:
//     you are buying A for B → use RateSell (the bank sells A); the
//     amount is divided.
//   - If RateBuy/RateSell is zero (happens for less liquid pairs),
//     fall back to RateCross. A row without a usable rate is passed over.
//   - Without such a row, and with neither currency the hryvnia: through
//     the hryvnia, amount to UAH and that to the to currency by the rules
//     above.
//
// The result through the hryvnia is an estimate, not a rate of the bank:
// the table does not say at what rate the bank exchanges such a pair. Use
// [Rates.Pair] to learn whether the table has the pair itself.
//
// A rate is the price of one major unit of A in major units of B. It
// is used as the decimal number it is written as (41.52), the
// arithmetic is exact, and the result is in the minor units of to (see
// [currency.Code.Decimals]), rounded once, half away from zero, also
// through the hryvnia: 1000 JPY at 0.2766 UAH is 27660 kopecks.
//
// If there is no such rate, or only one of amount.Code and to is 0 (an
// unknown currency), returns [ErrNoRate]. If the result does not fit in
// int64, returns an error that wraps [money.ErrOverflow]. A negative, NaN or
// infinite rate is an error as well.
func (rs Rates) Convert(amount money.Money, to currency.Code) (money.Money, error) {
	if amount.Code == to {
		return amount, nil
	}
	if e, ok := rs.exchange(amount.Code, to); ok {
		return convertAt(amount, to, e)
	}
	if amount.Code != currency.UAH && to != currency.UAH {
		sell, okSell := rs.exchange(amount.Code, currency.UAH)
		buy, okBuy := rs.exchange(currency.UAH, to)
		if okSell && okBuy {
			return convertAt(amount, to, sell, buy)
		}
	}

	return money.Money{}, fmt.Errorf("%w: %s → %s", ErrNoRate, amount.Code, to)
}

// exchange is one step of a conversion: multiply by rate or divide by it.
type exchange struct {
	from, to currency.Code
	rate     float64
	divide   bool
}

// exchange finds the first row of the pair with a rate for this direction.
// Code 0 is a row without a code or an amount in an unknown currency, never
// a match.
func (rs Rates) exchange(from, to currency.Code) (exchange, bool) {
	if from == 0 || to == 0 {
		return exchange{}, false
	}
	for i := range rs {
		e := exchange{from: from, to: to}
		switch a, b := currency.Code(rs[i].CurrencyCodeA), currency.Code(rs[i].CurrencyCodeB); {
		case from == a && to == b:
			e.rate = rs[i].RateBuy
		case from == b && to == a:
			e.rate, e.divide = rs[i].RateSell, true
		default:
			continue
		}
		if e.rate == 0 {
			e.rate = rs[i].RateCross
		}
		if e.rate != 0 {
			return e, true
		}
	}

	return exchange{}, false
}

// convertAt takes amount through the steps and returns the result in the
// minor units of to. Only the end result is rounded.
func convertAt(amount money.Money, to currency.Code, steps ...exchange) (money.Money, error) {
	exact := big.NewRat(to.MinorPerMajor(), amount.Code.MinorPerMajor())
	exact.Mul(exact, new(big.Rat).SetInt64(amount.Minor))
	rates := make([]string, len(steps))
	for i, e := range steps {
		if math.IsNaN(e.rate) || math.IsInf(e.rate, 0) {
			return money.Money{}, fmt.Errorf("bank: rate %v for %s → %s is not a finite number", e.rate, e.from, e.to)
		}
		if e.rate < 0 {
			return money.Money{}, fmt.Errorf("bank: rate %v for %s → %s is negative", e.rate, e.from, e.to)
		}

		// The shortest decimal form is the number the bank sent. Neither the
		// float64 nearest to it nor the one nearest to 1/rate is exact, and
		// either error is enough to round an exact half the wrong way.
		// SetString accepts everything FormatFloat prints for a finite value.
		rates[i] = strconv.FormatFloat(e.rate, 'g', -1, 64)
		rate, _ := new(big.Rat).SetString(rates[i])
		if e.divide {
			rate.Inv(rate)
		}
		exact.Mul(exact, rate)
	}

	minor, rem := new(big.Int).QuoRem(exact.Num(), exact.Denom(), new(big.Int))
	if rem.Abs(rem).Lsh(rem, 1).Cmp(exact.Denom()) >= 0 {
		minor.Add(minor, big.NewInt(int64(exact.Sign())))
	}
	if !minor.IsInt64() {
		return money.Money{}, fmt.Errorf("%w: %d %s → %s at rate %s", money.ErrOverflow, amount.Minor, amount.Code, to, strings.Join(rates, " and "))
	}

	return money.New(minor.Int64(), to), nil
}
