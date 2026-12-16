package installment

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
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
	// Kopecks holds the value in 1/100 of UAH. May be negative for
	// refunds; constructors clamp fractional inputs by rounding
	// half away from zero.
	Kopecks int64
}

// ErrInvalidMoney is returned by [Money.UnmarshalJSON], and by the
// methods that decode a response with an amount in it, when the value
// is not a decimal amount of hryvnias and whole kopecks that fits in
// int64.
var ErrInvalidMoney = errors.New("installment: invalid money value")

// NewMoney builds a [Money] from integer (hryvnia, kopecks) parts.
// Both parts must be non-negative; the sign of the resulting amount
// is positive. For a negative value (refund), negate the result
// with -.Kopecks.
func NewMoney(hryvnia, kopecks int64) Money {
	return Money{Kopecks: hryvnia*100 + kopecks}
}

// MoneyFromKopecks wraps a raw kopecks count.
func MoneyFromKopecks(kopecks int64) Money { return Money{Kopecks: kopecks} }

// MoneyFromMajor converts a hryvnia (major-unit) float to Money,
// rounding to the nearest kopeck (round half away from zero).
//
// Convenience only — for accounting-grade values prefer [NewMoney]
// or [MoneyFromKopecks]. Inputs whose absolute value exceeds
// MaxInt64/100 saturate at the int64 boundary.
func MoneyFromMajor(major float64) Money {
	if math.IsNaN(major) || math.IsInf(major, 0) {
		return Money{}
	}
	scaled := major * 100
	if scaled >= float64(math.MaxInt64) {
		return Money{Kopecks: math.MaxInt64}
	}
	if scaled <= float64(math.MinInt64) {
		return Money{Kopecks: math.MinInt64}
	}
	if scaled >= 0 {
		return Money{Kopecks: int64(scaled + 0.5)}
	}
	return Money{Kopecks: int64(scaled - 0.5)}
}

// Major returns the value as hryvnia (a float64). Precision is exact
// for |Kopecks| < 2^53; beyond that float64 starts losing low bits.
// Use [Money.String] when an exact decimal representation matters.
func (m Money) Major() float64 { return float64(m.Kopecks) / 100 }

// String formats Money as a fixed-point decimal with exactly 2
// decimals: "2499.99", "0.05", "-100.00". The output matches what
// MarshalJSON emits.
func (m Money) String() string {
	neg := m.Kopecks < 0
	abs := m.Kopecks
	if neg {
		abs = -abs
	}
	hr := abs / 100
	kop := abs % 100
	if neg {
		return fmt.Sprintf("-%d.%02d", hr, kop)
	}
	return fmt.Sprintf("%d.%02d", hr, kop)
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
// (2499.99, 100, 1.5) or as a JSON string holding the same text
// ("2499.99"). Decoding is exact: the kopecks are read from the decimal
// digits, not through float64. null and "" decode as zero.
//
// The text is an optional minus sign, digits, and optionally a point
// followed by digits. An amount is never rounded: a digit other than 0
// after the second decimal (1.005) is an error, while trailing zeros
// (1.500) are not.
//
// Returns [ErrInvalidMoney] for anything else, including exponent
// notation and an amount whose kopecks do not fit in int64. m is then
// left unchanged.
func (m *Money) UnmarshalJSON(data []byte) error {
	s, err := rawScalar(data)
	if err != nil {
		return fmt.Errorf("%w: %q: malformed JSON string", ErrInvalidMoney, redact.Snippet(data, invalidMoneySnippetBytes))
	}
	if s == "" {
		m.Kopecks = 0

		return nil
	}
	k, err := parseDecimalKopecks(s)
	if err != nil {
		return fmt.Errorf("%w: %q: %w", ErrInvalidMoney, redact.Snippet([]byte(s), invalidMoneySnippetBytes), err)
	}
	m.Kopecks = k

	return nil
}

// invalidMoneySnippetBytes bounds how much of a rejected value the
// decode error quotes.
const invalidMoneySnippetBytes = 64

// parseDecimalKopecks parses "-2499.99", "2499", "2499.9" and the like
// into kopecks.
func parseDecimalKopecks(s string) (int64, error) {
	unsigned, neg := strings.CutPrefix(s, "-")
	whole, frac, hasPoint := strings.Cut(unsigned, ".")
	if !isDigits(whole) || (hasPoint && !isDigits(frac)) {
		return 0, errors.New("not a decimal number")
	}
	if len(frac) > 2 {
		if strings.Trim(frac[2:], "0") != "" {
			return 0, errors.New("more than 2 decimal places")
		}
		frac = frac[:2]
	}

	// With the fraction padded to two digits the text spells the amount
	// in kopecks, so ParseInt range-checks the hryvnias, the shift, the
	// fraction and the sign at once, math.MinInt64 included.
	digits := whole + frac + "00"[len(frac):]
	if neg {
		digits = "-" + digits
	}
	k, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, errors.New("out of range")
	}

	return k, nil
}

func isDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return s != ""
}
