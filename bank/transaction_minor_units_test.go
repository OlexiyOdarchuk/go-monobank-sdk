package bank_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// VND has no decimals, but only operationAmount is in VND here: amount
// and balance are in the card's hryvnias.
func TestTransaction_VNDFromUAHCard(t *testing.T) {
	tx := decodeTx(t, `{"id":"tx-vnd","amount":-24050,"operationAmount":-150000,"currencyCode":704,"balance":512345}`)

	assert.Equal(t, currency.Code(704), tx.OperationAmount.Code)
	assert.InDelta(t, -150000, tx.OperationAmount.Major(), 0)

	assert.Equal(t, money.New(-24050, 0), tx.Amount)
	assert.Equal(t, money.New(512345, 0), tx.Balance)

	tx.SetAccountCurrency(currency.UAH)
	assert.Equal(t, "-240.50 UAH", tx.Amount.String())
	assert.Equal(t, "5123.45 UAH", tx.Balance.String())
}
