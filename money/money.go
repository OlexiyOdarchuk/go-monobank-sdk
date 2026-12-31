// Package money provides a typed representation of monetary amounts
// together with their currency — so "10 kopecks" and "10 cents" do
// not get conflated inside the same int64.
//
// The representation is a pair (Minor, Code), where Minor is the
// currency's minor unit (kopecks for UAH, cents for USD/EUR) and
// Code is the ISO 4217 numeric code. In JSON, [Money] serializes as
// a bare count of minor units (for wire compatibility with Mono's
// format, where amount and currency are separate fields) — parent
// structures set Code from the adjacent CurrencyCode field in their
// own [json.Unmarshaler].
package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// ErrOverflow is returned by [ParseMajor], [FromMajorChecked],
// [Money.Add], [Money.Sub], [Money.Mul] and [Money.ScaleChecked] when
// the int64 result would overflow. Callers that know their inputs are
// bounded (single transaction amounts, for
// example) can ignore this safely — but aggregate sums over a
// statement range should always check.
var ErrOverflow = errors.New("money: arithmetic overflow")

// Money is an amount in minor units (kopecks, cents) with its
// currency attached. The zero value is 0 in an unknown currency.
type Money struct {
	Minor int64
	Code  currency.Code
}

// New builds a Money from a minor-unit count and a currency.
func New(minor int64, code currency.Code) Money {
	return Money{Minor: minor, Code: code}
}

// FromMajor builds a Money from an amount in major units (hryvnias,
// dollars, ...) and a currency, rounding to the nearest minor unit
// (round half away from zero). The number of decimals comes from
// [currency.Code.Decimals]: 2 for most currencies, fewer or more for
// some (0 for JPY, 3 for KWD). It is the inverse of [Money.Major].
//
//	money.FromMajor(42.00, currency.UAH) // {Minor: 4200, Code: 980}
//	money.FromMajor(1.005, currency.UAH) // {Minor: 101,  Code: 980}
//	money.FromMajor(12.50, currency.JPY) // {Minor: 13,   Code: 392} (0 decimals)
//
// A fractional major is read as the shortest decimal number that
// converts to the same float64, so 1.005 is rounded as 1.005 and not
// as the binary value slightly below it. A whole major is taken as is.
//
// There is no error result: an amount that does not fit in int64
// (including ±Inf) saturates at math.MaxInt64 or math.MinInt64, and
// NaN gives 0. Use [FromMajorChecked] to get an error instead. To
// build Money from a human-entered decimal string, prefer
// [ParseMajor].
func FromMajor(major float64, code currency.Code) Money {
	minor, _ := fromMajor(major, code)

	return Money{Minor: minor, Code: code}
}

// FromMajorChecked is [FromMajor] that returns an error where
// FromMajor saturates: [ErrOverflow] when the amount does not fit in
// int64 (including ±Inf), and an error when major is NaN.
func FromMajorChecked(major float64, code currency.Code) (Money, error) {
	minor, err := fromMajor(major, code)
	if err != nil {
		return Money{}, err
	}

	return Money{Minor: minor, Code: code}, nil
}

// fromMajor returns the saturated value together with the error, so
// that both exported constructors share it.
func fromMajor(major float64, code currency.Code) (int64, error) {
	if math.IsNaN(major) {
		return 0, errors.New("money: major-unit amount is NaN")
	}
	if !math.IsInf(major, 0) {
		r := decimalValue(major)
		r.Mul(r, new(big.Rat).SetInt64(code.MinorPerMajor()))
		if minor, ok := roundToInt64(r); ok {
			return minor, nil
		}
	}

	return saturate(major < 0), fmt.Errorf("%w: %v %s", ErrOverflow, major, code)
}

// decimalValue returns the number a finite f stands for: a whole f
// exactly, a fractional f as the shortest decimal that converts back
// to it. The shortest form of a whole f can differ from f above 2^53.
func decimalValue(f float64) *big.Rat {
	if f == math.Trunc(f) {
		return new(big.Rat).SetFloat64(f)
	}
	// SetString accepts everything FormatFloat prints for a finite value.
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(f, 'g', -1, 64))

	return r
}

// roundToInt64 rounds r to the nearest integer, half away from zero.
// ok is false when that integer does not fit in int64.
func roundToInt64(r *big.Rat) (n int64, ok bool) {
	q, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Abs(rem).Lsh(rem, 1).Cmp(r.Denom()) >= 0 {
		q.Add(q, big.NewInt(int64(r.Sign())))
	}

	return q.Int64(), q.IsInt64()
}

func saturate(negative bool) int64 {
	if negative {
		return math.MinInt64
	}

	return math.MaxInt64
}

// UAH is the hryvnia-specific shorthand for
// FromMajor(major, currency.UAH): it turns 42.00 into 4200 kopecks.
// The vast majority of Mono integrations are UAH-only, and confusing
// hryvnias with kopecks (a 100× error) is the single most common
// money bug — this constructor makes the unit explicit at the call
// site.
//
//	inv := &acquiring.CreateInvoiceRequest{Amount: money.UAH(149.99).Minor}
func UAH(major float64) Money {
	return FromMajor(major, currency.UAH)
}

// ParseMajor parses a decimal string in major units ("42.00",
// "149.99", "-3.5") into Money using integer math, so values like
// "0.10" do not pick up the float64 representation error of the
// literal 0.10. The number of fractional digits accepted is capped
// by the currency's decimals; extra digits are an error rather than
// being silently truncated, so a typo cannot quietly drop kopecks. Extra
// zeros at the end lose nothing and are accepted: "1.500" UAH is 1.50,
// since the dot is always the decimal point.
// An amount whose minor units do not fit in int64 is [ErrOverflow].
//
//	m, err := money.ParseMajor("149.99", currency.UAH) // {14999, 980}
func ParseMajor(s string, code currency.Code) (Money, error) {
	if s == "" {
		return Money{}, fmt.Errorf("money: empty major-unit string")
	}
	input := s
	neg := false
	switch s[0] {
	case '+':
		s = s[1:]
	case '-':
		neg = true
		s = s[1:]
	}

	intPart, fracPart, _ := strings.Cut(s, ".")
	// A second dot ("1.2.3") makes the string not an amount at all, so it
	// is reported as such rather than as too many fractional digits.
	if (intPart == "" && fracPart == "") || strings.Contains(fracPart, ".") {
		return Money{}, fmt.Errorf("money: %q is not a valid amount", input)
	}

	decimals := code.Decimals()
	if len(fracPart) > decimals {
		fracPart = strings.TrimRight(fracPart, "0") // the padding below restores those that count
	}
	if len(fracPart) > decimals {
		return Money{}, fmt.Errorf("money: %q has more than %d fractional digits for %s", input, decimals, code)
	}

	for _, r := range intPart + fracPart {
		if _, err := digit(r); err != nil {
			return Money{}, fmt.Errorf("money: %q is not a valid amount: %w", input, err)
		}
	}

	// With the fraction padded to the currency's decimals, the digits
	// spell the amount in minor units ("1.5" UAH is "150"), so ParseInt
	// range-checks the digits, the shift, the fraction and the sign at
	// once, math.MinInt64 included.
	digits := intPart + fracPart + strings.Repeat("0", decimals-len(fracPart))
	if digits == "" {
		digits = "0" // ".0" in a currency without decimals
	}
	if neg {
		digits = "-" + digits
	}
	minor, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return Money{}, fmt.Errorf("%w: %q", ErrOverflow, input)
	}

	return Money{Minor: minor, Code: code}, nil
}

func digit(r rune) (int, error) {
	if r < '0' || r > '9' {
		return 0, fmt.Errorf("unexpected character %q", r)
	}
	return int(r - '0'), nil
}

// IsZero reports whether the amount is 0 (the currency is ignored).
func (m Money) IsZero() bool { return m.Minor == 0 }

// Equal reports whether two Money values are equal in both amount
// and currency.
func (m Money) Equal(other Money) bool {
	return m.Minor == other.Minor && m.Code == other.Code
}

// Add adds another Money of the same currency. Returns an error
// when the currencies differ (for cross-currency arithmetic use
// [bank.Rates.Convert]) or when the int64 result overflows
// ([ErrOverflow]). At the wire scale Mono uses (single-transaction
// amounts well under MaxInt64) overflow is practically impossible,
// but aggregating a multi-year statement can in theory reach the
// limit — the explicit error makes that visible.
func (m Money) Add(other Money) (Money, error) {
	if m.Code != other.Code {
		return Money{}, fmt.Errorf("money: cannot add %s + %s — different currencies", m.Code, other.Code)
	}
	sum, carry := bits.Add64(uint64(m.Minor), uint64(other.Minor), 0)
	// Signed overflow check: the carry out of the high bit and the
	// sign bit of the result must agree iff both inputs had the same
	// sign as the result. The simple form: overflow when the signs
	// of m and other agree but disagree with the result.
	if (m.Minor < 0) == (other.Minor < 0) && (m.Minor < 0) != (int64(sum) < 0) {
		_ = carry // silence linter; signed-overflow is what we care about
		return Money{}, fmt.Errorf("%w: %d + %d", ErrOverflow, m.Minor, other.Minor)
	}
	return Money{Minor: int64(sum), Code: m.Code}, nil
}

// Sub subtracts another Money of the same currency. The currency
// mismatch error is the same as for [Money.Add]; the overflow error
// is [ErrOverflow].
func (m Money) Sub(other Money) (Money, error) {
	if m.Code != other.Code {
		return Money{}, fmt.Errorf("money: cannot sub %s - %s — different currencies", m.Code, other.Code)
	}
	diff, _ := bits.Sub64(uint64(m.Minor), uint64(other.Minor), 0)
	// Signed-subtraction overflow: when the signs of m and other
	// differ AND the result disagrees with the sign of m.
	if (m.Minor < 0) != (other.Minor < 0) && (m.Minor < 0) != (int64(diff) < 0) {
		return Money{}, fmt.Errorf("%w: %d - %d", ErrOverflow, m.Minor, other.Minor)
	}
	return Money{Minor: int64(diff), Code: m.Code}, nil
}

// Neg returns Money with the sign flipped (the currency does not
// change). Note: math.MinInt64 has no positive counterpart in int64,
// so Neg on that exact value returns the same MinInt64 (a known
// two's-complement edge case). In practice no monetary value comes
// close to that boundary.
func (m Money) Neg() Money { return Money{Minor: -m.Minor, Code: m.Code} }

// Mul multiplies the amount by an integer scalar. Handy for
// aggregates like "10 units at this price". Returns [ErrOverflow]
// when m.Minor*n would overflow int64. For fractional multipliers
// (fees, percentages) use [Money.Scale].
func (m Money) Mul(n int64) (Money, error) {
	if m.Minor == 0 || n == 0 {
		return Money{Minor: 0, Code: m.Code}, nil
	}
	prod := m.Minor * n
	// Cheap overflow check that avoids 128-bit math: divide back and
	// compare. Works for every input except the
	// MinInt64 * -1 corner, which we detect explicitly.
	if (m.Minor == math.MinInt64 && n == -1) || (n == math.MinInt64 && m.Minor == -1) {
		return Money{}, fmt.Errorf("%w: %d * %d", ErrOverflow, m.Minor, n)
	}
	if prod/n != m.Minor {
		return Money{}, fmt.Errorf("%w: %d * %d", ErrOverflow, m.Minor, n)
	}
	return Money{Minor: prod, Code: m.Code}, nil
}

// Scale multiplies the amount by a fractional factor (for example
// 0.05 for a 5% fee), rounding to the nearest minor unit (banker's
// rounding is not used — plain "round half away from zero").
//
// A factor with at most 8 significant digits (0.05, 0.145, 41.4999)
// is used as that decimal number: 100 × 0.145 is 14.5 and gives 15. A
// fractional factor with more digits is treated as the result of float
// arithmetic, such as 1/rate: while the amount is at most 2^53 and the
// result is below 2^52 it is applied in float64, so 4221 × (1/42) is
// 100.5 and gives 101. Larger amounts and results are computed exactly.
//
// Such a factor stands for a number that float64 does not hold exactly, so a
// product that is a half in the exact arithmetic may be rounded either way. To
// convert by a rate of the bank use bank.Rates.Convert, which is exact.
//
// There is no error result: a result that does not fit in int64
// (including an infinite factor) saturates at math.MaxInt64 or
// math.MinInt64, and a NaN factor or 0 × ±Inf gives 0. Use
// [Money.ScaleChecked] to get an error instead.
func (m Money) Scale(factor float64) Money {
	minor, _ := m.scale(factor)

	return Money{Minor: minor, Code: m.Code}
}

// ScaleChecked is [Money.Scale] that returns an error where Scale
// saturates: [ErrOverflow] when the result does not fit in int64
// (including an infinite factor), and an error when the product is
// undefined (a NaN factor, or 0 × ±Inf).
func (m Money) ScaleChecked(factor float64) (Money, error) {
	minor, err := m.scale(factor)
	if err != nil {
		return Money{}, err
	}

	return Money{Minor: minor, Code: m.Code}, nil
}

// scale returns the saturated value together with the error, so that
// both exported methods share it.
func (m Money) scale(factor float64) (int64, error) {
	if math.IsNaN(factor) || (m.Minor == 0 && math.IsInf(factor, 0)) {
		return 0, fmt.Errorf("money: %d * %v is not a number", m.Minor, factor)
	}
	if m.Minor == 0 {
		return 0, nil
	}
	if math.IsInf(factor, 0) {
		return saturate((m.Minor < 0) != (factor < 0)), fmt.Errorf("%w: %d * %v", ErrOverflow, m.Minor, factor)
	}
	if minor, ok := scaleInFloat64(m.Minor, factor); ok {
		return minor, nil
	}
	r := decimalValue(factor)
	r.Mul(r, new(big.Rat).SetInt64(m.Minor))
	if minor, ok := roundToInt64(r); ok {
		return minor, nil
	}

	return saturate(r.Sign() < 0), fmt.Errorf("%w: %d * %v", ErrOverflow, m.Minor, factor)
}

// scaleInFloat64 handles factors that look computed rather than
// written. 1/42 is stored slightly below the true value, so an exact
// product would round 4221 × (1/42) down to 100, while the float64
// product is 100.5.
//
// The limit is 8 digits and not the 15 a float64 holds, because some
// reciprocals print short by accident: 1/0.3488 is 2.86697247706422.
// That cannot happen at 8 digits or fewer for a rate of up to 7.
//
// ok is false when the factor is not of that kind, or when the amount
// or the product is too large for float64 to hold to the unit.
func scaleInFloat64(minor int64, factor float64) (n int64, ok bool) {
	if minor < -(1<<53) || minor > 1<<53 || factor == math.Trunc(factor) {
		return 0, false
	}
	mantissa, _, _ := strings.Cut(strconv.FormatFloat(math.Abs(factor), 'e', -1, 64), "e")
	if digits := len(strings.Replace(mantissa, ".", "", 1)); digits <= 8 {
		return 0, false
	}
	// The explicit conversion keeps the compiler from fusing the product
	// with the addition below, which would differ between architectures.
	p := float64(float64(minor) * factor)
	if math.Abs(p) >= 1<<52 {
		return 0, false
	}
	// Not math.Round: the addition is rounded too, which catches products
	// one ulp below the half, such as 49 × (1/98).
	return int64(p + math.Copysign(0.5, p)), true
}

// Major returns the amount in major units (UAH/USD/EUR/...). The
// number of decimals comes from [currency.Code.Decimals]: 2 for most
// currencies, 0 for JPY (1250 yen = 1250 units, not 12.50). For a code
// that is not in ISO 4217 or has no minor unit there (XAU, XXX), 2
// decimals are assumed.
func (m Money) Major() float64 {
	d := m.Code.Decimals()
	if d == 0 {
		return float64(m.Minor)
	}
	return float64(m.Minor) / math.Pow10(d)
}

// String formats the amount as "42.50 UAH" (the number of decimals
// matches the currency — 2 for UAH, 0 for JPY etc.). Handy for logs
// and debugging.
func (m Money) String() string {
	// Integer arithmetic: going through Major loses minor units on
	// large amounts.
	sign, abs := "", uint64(m.Minor)
	if m.Minor < 0 {
		// Negated as uint64: math.MinInt64 has no positive int64.
		sign, abs = "-", -abs
	}
	decimals := m.Code.Decimals()
	if decimals == 0 {
		return fmt.Sprintf("%s%d %s", sign, abs, m.Code)
	}
	perMajor := uint64(m.Code.MinorPerMajor())

	return fmt.Sprintf("%s%d.%0*d %s", sign, abs/perMajor, decimals, abs%perMajor, m.Code)
}

// MarshalJSON serializes Money as a bare count of minor units —
// compatible with Mono's wire format (where amount and currency are
// separate fields).
func (m Money) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.Minor)
}

// UnmarshalJSON reads a bare int64 into Minor. Code stays zero —
// the parent structure sets it in its own UnmarshalJSON by copying
// from the adjacent CurrencyCode field.
func (m *Money) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &m.Minor)
}
