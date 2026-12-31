package main

import (
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func TestAdd(t *testing.T) {
	row := func(code int32, minor int64, cur currency.Code) bank.Transaction {
		return bank.Transaction{MCC: code, Amount: money.New(minor, cur)}
	}
	var got []group
	var err error
	for _, tx := range []bank.Transaction{
		row(5411, -100_50, currency.UAH), row(5814, -80_00, currency.UAH),
		row(5411, -20_00, currency.UAH), row(5411, 500_00, currency.UAH),
	} {
		if got, err = add(got, tx); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 ||
		got[0] != (group{mcc.CategoryGroceries, money.New(120_50, currency.UAH), 2}) ||
		got[1] != (group{mcc.CategoryRestaurants, money.New(80_00, currency.UAH), 1}) {
		t.Fatal(got)
	}
	if _, err = add(got, row(5411, -1, currency.USD)); err == nil {
		t.Fatal("two currencies were added up")
	}
}

func TestPeriod(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Kyiv")
	if err != nil {
		t.Skip(err)
	}
	// 25 October 2026 has 25 hours in Kyiv.
	from, to, err := period("2026-10-25", "2026-10-25", zone)
	if err != nil {
		t.Fatal(err)
	}
	if to.Sub(from) != 25*time.Hour-time.Second {
		t.Fatal(from, to)
	}
	if _, _, err = period("25.10.2026", "2026-10-25", zone); err == nil {
		t.Fatal("a day of another form was read")
	}
}
