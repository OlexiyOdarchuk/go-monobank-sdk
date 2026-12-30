package currency_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// Names and numbers are from ISO 4217 List Three as published on
// 2026-01-01. That list has no minor units: BYR had none (Unicode CLDR
// gives it 0 digits too), the others had two decimals in List One. CLDR has
// 0 for MRO, STD and SLL as well, but that is how it displays them.
func TestWithdrawnCodes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     currency.Code
		decimals int
	}{
		{"BYR", 974, 0},
		{"MRO", 478, 2},
		{"STD", 678, 2},
		{"VEF", 937, 2},
		{"CUC", 931, 2},
		{"HRK", 191, 2},
		{"SLL", 694, 2},
		{"ZWL", 932, 2},
		{"BGN", 975, 2},
	} {
		assert.Equal(t, tc.name, tc.code.String())
		assert.Equal(t, tc.decimals, tc.code.Decimals(), tc.name)

		got, ok := currency.FromAlpha3(tc.name)
		assert.True(t, ok, tc.name)
		assert.Equal(t, tc.code, got, tc.name)
		for _, s := range []string{tc.name, strconv.Itoa(int(tc.code))} {
			got, ok = currency.Parse(s)
			assert.True(t, ok, s)
			assert.Equal(t, tc.code, got, s)
		}
	}
}

// List Three has ANG (withdrawn 2025-03) under the number that List One
// gives its successor XCG, which replaced it at par.
func TestANGIsReadAsXCG(t *testing.T) {
	for name, read := range map[string]func(string) (currency.Code, bool){
		"Parse": currency.Parse, "FromAlpha3": currency.FromAlpha3,
	} {
		for _, s := range []string{"ANG", "XCG"} {
			got, ok := read(s)
			assert.True(t, ok, "%s(%q)", name, s)
			assert.Equal(t, currency.Code(532), got, "%s(%q)", name, s)
		}
	}
	assert.Equal(t, "XCG", currency.Code(532).String())
	assert.Equal(t, 2, currency.Code(532).Decimals())
}
