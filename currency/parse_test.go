package currency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

func TestParse(t *testing.T) {
	tests := map[string]struct {
		want currency.Code
		ok   bool
	}{
		"UAH":                  {currency.UAH, true}, // alpha-3
		"USD":                  {currency.USD, true},
		"980":                  {currency.UAH, true}, // числовий код рядком
		"840":                  {currency.USD, true},
		"1":                    {currency.Code(1), true},   // невідомий, але можливий
		"008":                  {currency.Code(8), true},   // три цифри, як у ISO 4217
		"999":                  {currency.Code(999), true}, // остання можлива
		"1000":                 {0, false},                 // у ISO 4217 три цифри
		"7777":                 {0, false},
		"000":                  {0, false},
		"-1":                   {0, false},
		"99999999999999999999": {0, false},
		"XYZ":                  {0, false}, // невідома alpha-3
		"":                     {0, false}, // порожня
		"uah":                  {0, false}, // case-sensitive
		"0":                    {0, false}, // нуль не є валідним кодом
		"-980":                 {0, false}, // відʼємний
		"98a":                  {0, false}, // не число і не alpha-3
	}
	for s, tc := range tests {
		got, ok := currency.Parse(s)
		assert.Equalf(t, tc.ok, ok, "%q ok-flag", s)
		assert.Equalf(t, tc.want, got, "%q code", s)
	}
}
