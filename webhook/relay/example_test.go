package relay_test

import (
	"encoding/json"
	"fmt"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

func ExampleFilter() {
	// Hryvnia donations of at least 100 UAH into one jar.
	minAmount := int64(100_00)
	jar := relay.Filter{
		Accounts:      []string{"jar-id"},
		Direction:     relay.Credit,
		MinAmount:     &minAmount,
		CurrencyCodes: []currency.Code{currency.UAH},
	}
	if err := jar.Validate(); err != nil {
		fmt.Println(err)
		return
	}

	// Spending in shops and cafés, as JSON.
	food := relay.Filter{
		Direction:  relay.Debit,
		Categories: []mcc.Category{mcc.CategoryGroceries, mcc.CategoryRestaurants},
		MCC:        []relay.MCCRange{{From: 5411, To: 5411}, {From: 5811, To: 5814}},
	}
	b, err := json.Marshal(food)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(string(b))
	// Output:
	// {"direction":"debit","mcc":[5411,[5811,5814]],"categories":["Groceries","Restaurants"]}
}

func ExampleFilter_UnmarshalJSON() {
	var f relay.Filter
	err := json.Unmarshal([]byte(`{"directon":"credit"}`), &f)
	fmt.Println(err)

	err = json.Unmarshal([]byte(`{"hold":false,"hold":true}`), &f)
	fmt.Println(err)

	err = json.Unmarshal([]byte(`{"mcc":[5411,[5811,5814]],"hold":false}`), &f)
	fmt.Println(err, len(f.MCC), *f.Hold)
	// Output:
	// relay: bad filter: unknown field "directon"
	// relay: bad filter: the filter has a key more than once
	// <nil> 2 false
}
