package skill_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func TestTotal(t *testing.T) {
	price, err := money.ParseMajor("42.05", currency.UAH)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := price.Add(money.New(95, currency.UAH))
	if err != nil || sum.Minor != 4300 {
		t.Fatal("expected exactly 43 UAH")
	}
	if _, err := sum.Add(money.New(1, currency.USD)); err == nil {
		t.Fatal("mixed currencies")
	}
}
