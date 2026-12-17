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

func TestTransaction_currencyTagging(t *testing.T) {
	const none = currency.Code(0)
	cases := map[string]struct {
		row        string
		op         currency.Code
		accountish currency.Code // Amount, Balance, CashbackAmount, CommissionRate
	}{
		// Equal non-zero amounts: tagged as before this change.
		"UAH row": {
			`{"id":"t","amount":-20000,"operationAmount":-20000,"currencyCode":980,"commissionRate":0,"cashbackAmount":100,"balance":50000}`,
			currency.UAH, currency.UAH,
		},
		"JPY from a UAH card": {jpyOnUAHCard, currency.JPY, none},
		// A 0 USD card check would otherwise tag the UAH balance as USD.
		"zero-amount foreign row": {
			`{"id":"t","amount":0,"operationAmount":0,"currencyCode":840,"commissionRate":0,"cashbackAmount":0,"balance":1000000}`,
			currency.USD, none,
		},
		"same currency, commission makes the amounts differ": {
			`{"id":"t","amount":-10150,"operationAmount":-10000,"currencyCode":980,"commissionRate":150,"cashbackAmount":0,"balance":50000}`,
			currency.UAH, none,
		},
		// The documented limit: a foreign row whose two amounts coincide
		// (1 euro cent from a USD account) is tagged with currencyCode.
		"foreign row whose amounts coincide": {
			`{"id":"t","amount":-1,"operationAmount":-1,"currencyCode":978,"commissionRate":0,"cashbackAmount":0,"balance":500}`,
			currency.EUR, currency.EUR,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tx := decodeTx(t, tc.row)
			assert.Equal(t, tc.op, tx.Currency)
			assert.Equal(t, tc.op, tx.OperationAmount.Code, "OperationAmount")
			assert.Equal(t, tc.accountish, tx.Amount.Code, "Amount")
			assert.Equal(t, tc.accountish, tx.Balance.Code, "Balance")
			assert.Equal(t, tc.accountish, tx.CashbackAmount.Code, "CashbackAmount")
			assert.Equal(t, tc.accountish, tx.CommissionRate.Code, "CommissionRate")
		})
	}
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
	assert.Equal(t, currency.Code(0), tx.CashbackAmount.Code, "untagged cashback stays untagged")
	assert.Equal(t, currency.UAH, tx.CommissionRate.Code)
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

// SetAccountCurrency also corrects a row the equal-amounts rule tagged
// with the operation's currency.
func TestTransaction_SetAccountCurrencyOverridesTaggedRow(t *testing.T) {
	tx := decodeTx(t, `{"id":"t","amount":-1,"operationAmount":-1,"currencyCode":978,"balance":500}`)
	require.Equal(t, currency.EUR, tx.Amount.Code)

	tx.SetAccountCurrency(currency.USD)

	assert.Equal(t, currency.USD, tx.Amount.Code)
	assert.Equal(t, currency.USD, tx.Balance.Code)
	assert.Equal(t, currency.EUR, tx.OperationAmount.Code)
}

// The equal-amounts rule tags commission and cashback with the
// operation's currency too. For JPY, which has no decimals, the wrong
// code also gives the wrong scale.
func TestTransaction_SetAccountCurrencyCommissionAndCashback(t *testing.T) {
	tx := decodeTx(t, `{"id":"t","amount":-1500,"operationAmount":-1500,"currencyCode":392,"commissionRate":150,"cashbackAmount":276,"balance":50000}`)
	require.Equal(t, "150 JPY", tx.CommissionRate.String())
	require.Equal(t, "276 JPY", tx.CashbackAmount.String())

	tx.SetAccountCurrency(currency.UAH)

	assert.Equal(t, "1.50 UAH", tx.CommissionRate.String())
	assert.Equal(t, "2.76 UAH", tx.CashbackAmount.String())
	assert.Equal(t, "-1500 JPY", tx.OperationAmount.String(), "stays the operation's currency")
}
