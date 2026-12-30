package installment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// Money is an exact UAH amount used in installment payloads.
// Internally a count of kopecks (1 UAH = 100 kopecks). The wire
// format is a JSON number with up to 2 decimal places — Mono's
// installment API does not accept other currencies, so a single
// fixed scale of 100 is correct.
//
// Two motivations for the type:
//
//  1. The float64 representation that the package historically used
//     silently loses cents on values near 2^53/100 and on every
//     repeated addition. Banking arithmetic must round-trip
//     exactly.
//  2. JSON numbers are parsed through float64 by Go's encoding/json
//     by default; using a custom UnmarshalJSON ensures the decimal
//     representation is preserved bit-for-bit on the way in too.
//
// Construction:
//
//	installment.NewMoney(2499, 99)          // 2499.99 UAH
//	installment.MoneyFromKopecks(249999)    // 2499.99 UAH
//	installment.MoneyFromMajor(2499.99)     // convenience — rounds half away from zero
//
// Arithmetic is done on the integer Kopecks field directly.
type Money struct {
	// Kopecks holds the value in 1/100 of UAH. A negative value can be
	// represented, but [Client.CreateOrder] and [Client.ReturnOrder]
	// refuse it with [ErrBelowMinimum].
	Kopecks int64
}

// ErrInvalidMoney is returned by [Money.UnmarshalJSON], and by the
// methods that decode a response with an amount in it, when the value
// is not a decimal amount of hryvnias and whole kopecks that fits in
// int64.
var ErrInvalidMoney = errors.New("installment: invalid money value")

// NewMoney builds a [Money] of hryvnia*100 + kopecks kopecks:
// NewMoney(2499, 99) is 2499.99. A result that does not fit in int64
// saturates at math.MaxInt64 or math.MinInt64.
//
// Pass kopecks in 0..99. It is not checked, only added, so
// NewMoney(1, 150) is 2.50 and NewMoney(1, -50) is 0.50. For a negative
// amount use [MoneyFromKopecks]: -1.50 is MoneyFromKopecks(-150).
func NewMoney(hryvnia, kopecks int64) Money {
	total := big.NewInt(hryvnia)
	total.Mul(total, big.NewInt(100)).Add(total, big.NewInt(kopecks))
	switch {
	case total.IsInt64():
		return Money{Kopecks: total.Int64()}
	case total.Sign() < 0:
		return Money{Kopecks: math.MinInt64}
	default:
		return Money{Kopecks: math.MaxInt64}
	}
}

// MoneyFromKopecks wraps a raw kopecks count.
func MoneyFromKopecks(kopecks int64) Money { return Money{Kopecks: kopecks} }

// MoneyFromMajor converts a hryvnia (major-unit) float to Money,
// rounding to the nearest kopeck (round half away from zero). A
// fractional major is read as the shortest decimal number that
// converts to the same float64, so 1.005 gives 1.01, although the
// float64 itself is slightly below 1.005.
//
// Convenience only — for accounting-grade values prefer [NewMoney]
// or [MoneyFromKopecks]. An amount whose kopecks do not fit in int64
// saturates at math.MaxInt64 or math.MinInt64. NaN and ±Inf give zero.
func MoneyFromMajor(major float64) Money {
	if math.IsNaN(major) || math.IsInf(major, 0) {
		return Money{}
	}

	return Money{Kopecks: money.FromMajor(major, currency.UAH).Minor}
}

// Major returns the value as hryvnia (a float64). Precision is exact
// for |Kopecks| < 2^53; beyond that float64 starts losing low bits.
// Use [Money.String] when an exact decimal representation matters.
func (m Money) Major() float64 { return float64(m.Kopecks) / 100 }

// String formats Money as a fixed-point decimal with exactly 2
// decimals: "2499.99", "0.05", "-100.00". The output matches what
// MarshalJSON emits.
func (m Money) String() string {
	sign, abs := "", uint64(m.Kopecks)
	if m.Kopecks < 0 {
		// Negated as uint64: -math.MinInt64 does not fit in int64.
		sign, abs = "-", -abs
	}

	return fmt.Sprintf("%s%d.%02d", sign, abs/100, abs%100)
}

// IsZero reports whether the amount is exactly zero.
func (m Money) IsZero() bool { return m.Kopecks == 0 }

// MarshalJSON emits Money as a JSON number with exactly 2 decimals.
// For example: 2499.99 or 0.05. Trailing zeros are kept so the wire
// representation is stable and round-trips through `cat | jq`.
func (m Money) MarshalJSON() ([]byte, error) {
	return []byte(m.String()), nil
}

// UnmarshalJSON accepts an amount of hryvnias as a JSON number
// (2499.99, 100, 1.5, 1E+3) or as a JSON string holding the same text
// ("2499.99"). Decoding is exact: the kopecks are read from the decimal
// digits, not through float64. null decodes as zero; an empty string is
// not an amount.
//
// The text is an optional minus sign, digits, optionally a point followed
// by digits, and optionally an exponent: e or E, an optional sign and
// digits. An amount is never rounded: one that is not a whole number of
// kopecks (1.005, 1e-3) is an error, while trailing zeros (1.500) are not.
//
// Returns [ErrInvalidMoney] for anything else, including an amount whose
// kopecks do not fit in int64. The error does not repeat the value, and m
// is left unchanged.
func (m *Money) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if string(data) == "null" {
		m.Kopecks = 0

		return nil
	}
	s := string(data)
	if len(data) > 0 && data[0] == '"' {
		s = ""
		if json.Unmarshal(data, &s) != nil {
			return fmt.Errorf("%w: %w", ErrInvalidMoney, errNotDecimal)
		}
	}
	k, err := parseKopecks(s)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidMoney, err)
	}
	m.Kopecks = k

	return nil
}

var (
	errNotDecimal      = errors.New("not a decimal number")
	errTooManyDecimals = errors.New("more than 2 decimal places")
	errOutOfRange      = errors.New("out of range")
)

// parseKopecks parses "-2499.99", "2499", "2499.9", "1E+3" and the like into
// kopecks.
func parseKopecks(s string) (int64, error) {
	unsigned, neg := strings.CutPrefix(s, "-")
	mantissa, exponent := unsigned, ""
	if i := strings.IndexAny(unsigned, "eE"); i >= 0 {
		mantissa, exponent = unsigned[:i], unsigned[i+1:]
		if sign := strings.TrimLeft(exponent, "+-"); len(exponent)-len(sign) > 1 || !isDigits(sign) {
			return 0, errNotDecimal
		}
	}
	whole, frac, hasPoint := strings.Cut(mantissa, ".")
	if !isDigits(whole) || (hasPoint && !isDigits(frac)) {
		return 0, errNotDecimal
	}

	// The amount is digits * 10^zeros kopecks, with no zero at the end of
	// digits: a negative zeros then leaves a part of a kopeck.
	all := whole + frac
	digits := strings.TrimRight(all, "0")
	if digits == "" {
		return 0, nil
	}
	zeros := 2 - len(frac) + len(all) - len(digits)
	if exponent != "" {
		e, err := strconv.Atoi(exponent)
		if err != nil || max(e, -e) > maxExponent {
			// Longer than any number that has digits to match it.
			if exponent[0] == '-' {
				return 0, errTooManyDecimals
			}

			return 0, errOutOfRange
		}
		zeros += e
	}
	if zeros < 0 {
		return 0, errTooManyDecimals
	}
	digits = strings.TrimLeft(digits, "0")
	const maxDigits = 19 // of an int64
	if len(digits)+zeros > maxDigits {
		return 0, errOutOfRange
	}
	digits += strings.Repeat("0", zeros)
	// With the sign in the text ParseInt also takes math.MinInt64.
	if neg {
		digits = "-" + digits
	}
	k, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, errOutOfRange
	}

	return k, nil
}

// maxExponent bounds the exponent of an amount so that adding it to a length
// cannot overflow. An amount beyond it would need a gigabyte of digits.
const maxExponent = 1_000_000_000

func isDigits(s string) bool {
	return s != "" && onlyDigits(s)
}
