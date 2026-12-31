package acquiring_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

const reconcileInvoiceID = "inv-1"

func uah(minor int64) money.Money { return money.New(minor, currency.UAH) }

func TestReconcileStatement_currencyMismatch(t *testing.T) {
	stmt := []acquiring.StatementInvoice{
		{InvoiceID: reconcileInvoiceID, Amount: uah(10000), Currency: currency.UAH, Status: acquiring.StatusSuccess},
	}
	local := map[string]acquiring.LocalPayment{
		reconcileInvoiceID: {Amount: money.New(10000, currency.USD)},
	}

	rec := acquiring.ReconcileStatement(stmt, local)
	require.Len(t, rec.Mismatches, 1)
	m := rec.Mismatches[0]
	assert.Equal(t, "currency", m.Reason)
	assert.Equal(t, currency.USD, m.LocalAmount.Code)
	assert.Equal(t, currency.UAH, m.RemoteAmount.Code)
}

// A local amount without a currency code compares minor units only,
// as before.
func TestReconcileStatement_noLocalCurrency(t *testing.T) {
	stmt := []acquiring.StatementInvoice{
		{InvoiceID: reconcileInvoiceID, Amount: uah(10000), Currency: currency.UAH},
	}
	local := map[string]acquiring.LocalPayment{reconcileInvoiceID: {Amount: money.Money{Minor: 10000}}}

	assert.True(t, acquiring.ReconcileStatement(stmt, local).Clean())
}

func TestReconcileStatement_refundUnknownLocally(t *testing.T) {
	stmt := []acquiring.StatementInvoice{{
		InvoiceID: reconcileInvoiceID, Amount: uah(10000), Currency: currency.UAH, Status: acquiring.StatusSuccess,
		CancelList: []acquiring.StatementRefund{
			{Amount: uah(3000), Currency: currency.UAH},
			{Amount: uah(2000), Currency: currency.UAH},
		},
	}}
	none := uah(0)
	local := map[string]acquiring.LocalPayment{
		reconcileInvoiceID: {Amount: uah(10000), Status: acquiring.StatusSuccess, Refunded: &none},
	}

	rec := acquiring.ReconcileStatement(stmt, local)
	require.Len(t, rec.Mismatches, 1)
	m := rec.Mismatches[0]
	assert.Equal(t, "refund", m.Reason)
	assert.Equal(t, int64(0), m.LocalRefunded.Minor)
	assert.Equal(t, uah(5000), m.RemoteRefunded)
}

func TestReconcileStatement_refundKnownLocally(t *testing.T) {
	stmt := []acquiring.StatementInvoice{{
		InvoiceID: reconcileInvoiceID, Amount: uah(10000), Currency: currency.UAH,
		CancelList: []acquiring.StatementRefund{{Amount: uah(3000), Currency: currency.UAH}},
	}}
	refunded := uah(3000)
	local := map[string]acquiring.LocalPayment{reconcileInvoiceID: {Amount: uah(10000), Refunded: &refunded}}

	assert.True(t, acquiring.ReconcileStatement(stmt, local).Clean())
}

// Without Refunded the local record knows of no refunds.
func TestReconcileStatement_refundWithoutRefunded(t *testing.T) {
	row := acquiring.StatementInvoice{InvoiceID: reconcileInvoiceID, Amount: uah(10000), Currency: currency.UAH}
	local := map[string]acquiring.LocalPayment{reconcileInvoiceID: {Amount: uah(10000)}}
	assert.True(t, acquiring.ReconcileStatement([]acquiring.StatementInvoice{row}, local).Clean())

	row.CancelList = []acquiring.StatementRefund{{Amount: uah(3000), Currency: currency.UAH}}
	assert.Equal(t, []acquiring.Mismatch{{
		InvoiceID: reconcileInvoiceID, Reason: "refund", LocalRefunded: uah(0), RemoteRefunded: uah(3000),
	}}, acquiring.ReconcileStatement([]acquiring.StatementInvoice{row}, local).Mismatches)
}

// A row built without any currency code must still have its amount
// compared; a missing code is not a currency mismatch.
func TestReconcileStatement_noRemoteCurrencyComparesAmount(t *testing.T) {
	stmt := []acquiring.StatementInvoice{
		{InvoiceID: reconcileInvoiceID, Amount: money.Money{Minor: 9000}},
	}
	local := map[string]acquiring.LocalPayment{reconcileInvoiceID: {Amount: uah(10000)}}

	rec := acquiring.ReconcileStatement(stmt, local)
	require.Len(t, rec.Mismatches, 1)
	assert.Equal(t, "amount", rec.Mismatches[0].Reason)
}
