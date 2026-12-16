package bank_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// A 1000 JPY purchase on a UAH card: currencyCode is the operation's
// currency (checked live on 2026-12-16), amount and balance are in the
// account's.
const jpyOnUAHCard = `{
	"id":"tx-jpy",
	"time":1765880000,
	"description":"Tokyo",
	"mcc":5812,
	"originalMcc":5812,
	"hold":true,
	"amount":-27660,
	"operationAmount":-1000,
	"currencyCode":392,
	"commissionRate":0,
	"cashbackAmount":276,
	"balance":1000000
}`

var jpyRates = bank.Rates{{CurrencyCodeA: 392, CurrencyCodeB: 980, RateCross: 0.2766}}

func decodeTx(t *testing.T, in string) bank.Transaction {
	t.Helper()
	var tx bank.Transaction
	require.NoError(t, json.Unmarshal([]byte(in), &tx))

	return tx
}

func TestTransaction_currencyCodeTagsOnlyOperationAmount(t *testing.T) {
	tx := decodeTx(t, jpyOnUAHCard)

	assert.Equal(t, currency.JPY, tx.Currency)
	assert.Equal(t, currency.JPY, tx.OperationAmount.Code)
	assert.Equal(t, int64(-1000), tx.OperationAmount.Minor)

	// The row does not say which currency the account is in.
	assert.Equal(t, currency.Code(0), tx.Amount.Code, "Amount is in the account currency")
	assert.Equal(t, currency.Code(0), tx.Balance.Code, "Balance is in the account currency")
	assert.Equal(t, currency.Code(0), tx.CashbackAmount.Code, "cashback is UAH or miles")
	assert.Equal(t, currency.Code(0), tx.CommissionRate.Code, "the spec does not name its currency")
	assert.Equal(t, int64(-27660), tx.Amount.Minor)
	assert.Equal(t, int64(1000000), tx.Balance.Minor)
	assert.Equal(t, int64(276), tx.CashbackAmount.Minor)
}

// Tagged with currencyCode, the UAH amount of a JPY payment was read as
// 27660 yen and converted to about -7650 UAH instead of -276.60.
func TestTransaction_crossCurrencyAmountIsNotConvertedAsOperationCurrency(t *testing.T) {
	tx := decodeTx(t, jpyOnUAHCard)

	got, err := jpyRates.Convert(tx.Amount, currency.UAH)
	require.ErrorIs(t, err, bank.ErrNoRate, "converted %d minor units as %s: %s", tx.Amount.Minor, tx.Amount.Code, got)

	op, err := jpyRates.Convert(tx.OperationAmount, currency.UAH)
	require.NoError(t, err)
	assert.Equal(t, int64(-27660), op.Minor)
	assert.Equal(t, currency.UAH, op.Code)
}

func TestTransaction_SetAccountCurrency(t *testing.T) {
	tx := decodeTx(t, jpyOnUAHCard)
	tx.SetAccountCurrency(currency.UAH)

	assert.Equal(t, currency.UAH, tx.Amount.Code)
	assert.Equal(t, currency.UAH, tx.Balance.Code)
	assert.Equal(t, currency.JPY, tx.OperationAmount.Code, "stays the operation's currency")
	assert.Equal(t, currency.Code(0), tx.CashbackAmount.Code)
	assert.Equal(t, currency.Code(0), tx.CommissionRate.Code)
	assert.Equal(t, "-276.60 UAH", tx.Amount.String())

	got, err := jpyRates.Convert(tx.Amount, currency.UAH)
	require.NoError(t, err)
	assert.Equal(t, int64(-27660), got.Minor)
}

func TestTransactions_SetAccountCurrency(t *testing.T) {
	var txs bank.Transactions
	uahRow := `{"id":"tx-2","amount":-500,"operationAmount":-500,"currencyCode":980,"balance":999500}`
	require.NoError(t, json.Unmarshal([]byte(`[`+jpyOnUAHCard+`,`+uahRow+`]`), &txs))
	require.Len(t, txs, 2)

	txs.SetAccountCurrency(currency.UAH)

	for _, tx := range txs {
		assert.Equal(t, currency.UAH, tx.Amount.Code, tx.ID)
		assert.Equal(t, currency.UAH, tx.Balance.Code, tx.ID)
	}
	assert.Equal(t, currency.JPY, txs[0].OperationAmount.Code)
	assert.Equal(t, currency.UAH, txs[1].OperationAmount.Code)

	var empty bank.Transactions
	empty.SetAccountCurrency(currency.UAH) // a nil statement is not an error
}
