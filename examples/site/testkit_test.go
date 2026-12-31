package site_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// region: rates
func TestPriceInHryvnias(t *testing.T) {
	server := monobanktest.NewServer(t).WithRates(bank.Rates{
		{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 41.5, RateSell: 42},
	})
	client := bank.New(server.Option()) // sends its requests to the fake bank
	defer client.Close()

	rates, err := client.Rates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := rates.Convert(money.New(100_00, currency.USD), currency.UAH)
	if err != nil || got != money.New(4150_00, currency.UAH) {
		t.Fatalf("100 USD = %v, %v", got, err)
	}
}

// endregion
