# Amounts and currencies

Use `money.New` for integer minor units and `money.ParseMajor` for decimal text.
The currency determines the exponent. A blanket multiplication by 100 breaks
currencies with zero or three decimal places. Check errors from `money.Money.Add`
for overflow and currency mismatch.

<!-- example: money -->
```go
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
```

For an acquiring invoice, pass the minor amount and numeric ISO currency code
in their separate request fields. For business account balances use
`business.Account.BalanceMoneyChecked` at the boundary to handle the decimal
balance. Installment uses its own decimal wire representation. Use
`installment.NewMoney` with hryvnias and kopecks.

For a transaction's merchant category use `bank.Transaction.MCCCode` and
`mcc.Code.Category`. Keep a fallback for categories added by the bank.
