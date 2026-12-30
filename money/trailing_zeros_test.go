package money_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// Zeros past the currency's decimals do not change the amount.
func TestParseMajor_trailingZeros(t *testing.T) {
	for _, tc := range []struct {
		in   string
		code currency.Code
		want int64
	}{
		{"1.500", currency.UAH, 150},
		{"-1.050000", currency.UAH, -105},
		{"0.000", currency.UAH, 0},
		{".100", currency.UAH, 10},
		{"1250.0", currency.JPY, 1250},
		{"125.00", 974, 125}, // BYR has no decimals
		{"1.2340", currency.KWD, 1234},
		{"92233720368547758.070", currency.UAH, 9223372036854775807},
		// Nothing but zeros past the decimals.
		{".0", currency.JPY, 0},
		{"-.00", currency.JPY, 0},
		{"+.0", currency.KRW, 0},
		{".000", 974, 0},
		{".000", currency.UAH, 0},
		{"1." + strings.Repeat("0", 1000), currency.UAH, 100},
	} {
		m, err := money.ParseMajor(tc.in, tc.code)
		assert.NoError(t, err, tc.in)
		assert.Equal(t, money.New(tc.want, tc.code), m, tc.in)
	}

	_, err := money.ParseMajor("92233720368547758.080", currency.UAH)
	assert.ErrorIs(t, err, money.ErrOverflow)
}

func TestParseMajor_lostDigitsStayAnError(t *testing.T) {
	for in, want := range map[string]string{
		"1.5001":  `money: "1.5001" has more than 2 fractional digits for UAH`,
		"1.0050":  `money: "1.0050" has more than 2 fractional digits for UAH`,
		"1.x00":   `money: "1.x00" is not a valid amount: unexpected character 'x'`,
		"1.500.0": `money: "1.500.0" is not a valid amount`,
	} {
		m, err := money.ParseMajor(in, currency.UAH)
		assert.Zero(t, m, in)
		assert.EqualError(t, err, want, in)
	}
	for _, in := range []string{"12.50", ".", "-.", "+.", ""} {
		_, err := money.ParseMajor(in, currency.JPY)
		assert.Error(t, err, in)
		assert.NotErrorIs(t, err, money.ErrOverflow, in)
	}
}
