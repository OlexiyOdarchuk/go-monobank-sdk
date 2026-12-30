package money_test

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func TestParseMajor_int64Boundaries(t *testing.T) {
	cases := []struct {
		in       string
		code     currency.Code
		want     int64
		overflow bool
	}{
		// Overflow in the shift into minor units, in the integer digits
		// and in the fraction.
		{in: "100000000000000000", code: currency.UAH, overflow: true},
		{in: "21000000000000000000", code: currency.UAH, overflow: true},
		{in: "92233720368547758.08", code: currency.UAH, overflow: true},

		{in: "92233720368547758.06", code: currency.UAH, want: math.MaxInt64 - 1},
		{in: "92233720368547758.07", code: currency.UAH, want: math.MaxInt64},
		{in: "+92233720368547758.07", code: currency.UAH, want: math.MaxInt64},
		{in: "+92233720368547758.08", code: currency.UAH, overflow: true},
		{in: "-92233720368547758.07", code: currency.UAH, want: -math.MaxInt64},
		{in: "-92233720368547758.08", code: currency.UAH, want: math.MinInt64},
		{in: "-92233720368547758.09", code: currency.UAH, overflow: true},
		{in: "92233720368547758", code: currency.UAH, want: 9223372036854775800},
		{in: "92233720368547758.", code: currency.UAH, want: 9223372036854775800},
		{in: "92233720368547759", code: currency.UAH, overflow: true},
		{in: "-92233720368547759", code: currency.UAH, overflow: true},
		{in: "-100000000000000000", code: currency.UAH, overflow: true},

		{in: "9223372036854775807", code: currency.JPY, want: math.MaxInt64},
		{in: "9223372036854775808", code: currency.JPY, overflow: true},
		{in: "-9223372036854775808", code: currency.JPY, want: math.MinInt64},
		{in: "-9223372036854775809", code: currency.JPY, overflow: true},
		// Above MaxUint64 as well as above MaxInt64.
		{in: "18446744073709551616", code: currency.JPY, overflow: true},
		{in: "-18446744073709551616", code: currency.JPY, overflow: true},

		{in: "9223372036854775.807", code: currency.KWD, want: math.MaxInt64},
		{in: "9223372036854775.808", code: currency.KWD, overflow: true},
		{in: "-9223372036854775.808", code: currency.KWD, want: math.MinInt64},
		{in: "-9223372036854775.809", code: currency.KWD, overflow: true},

		{in: "0", code: currency.UAH},
		{in: "-0", code: currency.UAH},
		{in: "-0.00", code: currency.UAH},
		{in: "+0.0", code: currency.UAH},
		{in: "-.01", code: currency.UAH, want: -1},
		{in: "0000000000000000000000000042.5", code: currency.UAH, want: 4250},
		{in: "-0000000000000000000000000042.5", code: currency.UAH, want: -4250},
	}
	for _, c := range cases {
		t.Run(c.in+" "+c.code.String(), func(t *testing.T) {
			m, err := money.ParseMajor(c.in, c.code)
			if c.overflow {
				require.ErrorIs(t, err, money.ErrOverflow)
				assert.Zero(t, m)

				return
			}
			require.NoError(t, err)
			assert.Equal(t, money.New(c.want, c.code), m)
		})
	}
}

func TestParseMajor_invalidIsNotOverflow(t *testing.T) {
	inputs := []string{
		"", "+", "-", ".", "-.", "+.", "--1", "+-1", " 1", "1 ", "1,5", "1e3", "1_000",
		"1.231", "92233720368547758.071", "99999999999999999999.999",
		// Too large and malformed at once: the syntax error wins.
		"99999999999999999999x", "99999999999999999999.x",
	}
	for _, in := range inputs {
		t.Run(in, func(t *testing.T) {
			_, err := money.ParseMajor(in, currency.UAH)
			require.Error(t, err)
			assert.NotErrorIs(t, err, money.ErrOverflow)
		})
	}
}

// Every well-formed input either parses to the value math/big computes
// or, when that value does not fit in int64, returns ErrOverflow.
func TestParseMajor_matchesBigInt(t *testing.T) {
	rng := rand.New(rand.NewPCG(52, 1)) //nolint:gosec // fixed seed for a reproducible property test
	randomDigits := func(n int) string {
		var b strings.Builder
		for range n {
			b.WriteByte(byte('0' + rng.IntN(10)))
		}

		return b.String()
	}
	for _, code := range []currency.Code{currency.JPY, currency.UAH, currency.KWD} {
		decimals := code.Decimals()
		for range 20_000 {
			intPart := randomDigits(rng.IntN(24))
			fracPart := randomDigits(rng.IntN(decimals + 1))
			if intPart == "" && fracPart == "" {
				continue
			}
			sign := []string{"", "+", "-"}[rng.IntN(3)]
			in := sign + intPart
			if fracPart != "" || rng.IntN(2) == 0 {
				in += "." + fracPart
				// Zeros past the decimals leave the value as it is.
				if len(fracPart) == decimals {
					in += strings.Repeat("0", rng.IntN(4))
				}
			}

			want, ok := new(big.Int).SetString(intPart+fracPart+strings.Repeat("0", decimals-len(fracPart)), 10)
			require.True(t, ok)
			if sign == "-" {
				want.Neg(want)
			}

			m, err := money.ParseMajor(in, code)
			switch {
			case want.IsInt64() && (err != nil || m.Minor != want.Int64()):
				t.Fatalf("ParseMajor(%q, %s) = %d, %v; want %s", in, code, m.Minor, err, want)
			case !want.IsInt64() && err == nil:
				t.Fatalf("ParseMajor(%q, %s) = %d, nil; want ErrOverflow (exact value %s)", in, code, m.Minor, want)
			case !want.IsInt64():
				require.ErrorIs(t, err, money.ErrOverflow, "input %q, currency %s", in, code)
			}
		}
	}
}
