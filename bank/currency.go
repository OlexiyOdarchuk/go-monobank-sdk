package bank

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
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
// one does; epoch.Seconds alone would fail on it.
func (r *Rate) UnmarshalJSON(data []byte) error {
	type raw Rate
	var aux struct {
		raw
		// Shallower than raw.Date, so encoding/json fills this one: null
		// leaves the pointer nil and never reaches epoch.Seconds.
		Date *epoch.Seconds `json:"date"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*r = Rate(aux.raw)
	if aux.Date != nil {
		r.Date = *aux.Date
	}

	return nil
}

// Rates is a slice of [Rate].
type Rates []Rate

// ErrNoRate indicates that the list has no rate for the given pair
// (neither direct nor reverse).
var ErrNoRate = errors.New("bank: no rate for the requested currency pair")

// Convert converts amount into the to currency using the rates in
// this snapshot. If amount.Code == to, returns amount unchanged.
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
//     fall back to RateCross.
//
// A rate is the price of one major unit of A in major units of B. It
// is used as the decimal number it is written as (41.52), the
// arithmetic is exact, and the result is in the minor units of to (see
// [currency.Code.Decimals]), rounded once, half away from zero: 1000
// JPY at 0.2766 UAH is 27660 kopecks.
//
// If the pair is absent, returns [ErrNoRate]. If the result does not
// fit in int64, returns an error that wraps [money.ErrOverflow]. A
// negative, NaN or infinite rate is an error as well.
func (rs Rates) Convert(amount money.Money, to currency.Code) (money.Money, error) {
	if amount.Code == to {
		return amount, nil
	}

	for _, r := range rs {
		a := currency.Code(r.CurrencyCodeA)
		b := currency.Code(r.CurrencyCodeB)

		switch {
		case amount.Code == a && to == b:
			// Conversion A → B: multiply.
			rate := r.RateBuy
			if rate == 0 {
				rate = r.RateCross
			}
			if rate == 0 {
				continue
			}

			return convertAt(amount, to, rate, false)

		case amount.Code == b && to == a:
			// Conversion B → A: divide.
			rate := r.RateSell
			if rate == 0 {
				rate = r.RateCross
			}
			if rate == 0 {
				continue
			}

			return convertAt(amount, to, rate, true)
		}
	}
	return money.Money{}, fmt.Errorf("%w: %s → %s", ErrNoRate, amount.Code, to)
}

// convertAt multiplies amount by a non-zero rate, or divides it by the
// rate, and returns the result in the minor units of to.
func convertAt(amount money.Money, to currency.Code, rate float64, divide bool) (money.Money, error) {
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return money.Money{}, fmt.Errorf("bank: rate %v for %s → %s is not a finite number", rate, amount.Code, to)
	}
	if rate < 0 {
		return money.Money{}, fmt.Errorf("bank: rate %v for %s → %s is negative", rate, amount.Code, to)
	}

	// The shortest decimal form is the number the bank sent. Neither the
	// float64 nearest to it nor the one nearest to 1/rate is exact, and
	// either error is enough to round an exact half the wrong way.
	// SetString accepts everything FormatFloat prints for a finite value.
	exact, _ := new(big.Rat).SetString(strconv.FormatFloat(rate, 'g', -1, 64))
	if divide {
		exact.Inv(exact)
	}
	exact.Mul(exact, big.NewRat(to.MinorPerMajor(), amount.Code.MinorPerMajor()))
	exact.Mul(exact, new(big.Rat).SetInt64(amount.Minor))

	minor, rem := new(big.Int).QuoRem(exact.Num(), exact.Denom(), new(big.Int))
	if rem.Abs(rem).Lsh(rem, 1).Cmp(exact.Denom()) >= 0 {
		minor.Add(minor, big.NewInt(int64(exact.Sign())))
	}
	if !minor.IsInt64() {
		return money.Money{}, fmt.Errorf("%w: %d %s → %s at rate %v", money.ErrOverflow, amount.Minor, amount.Code, to, rate)
	}

	return money.New(minor.Int64(), to), nil
}
