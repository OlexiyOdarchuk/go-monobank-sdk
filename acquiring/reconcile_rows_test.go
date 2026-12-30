package acquiring_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func refundOf(minor int64, code currency.Code) acquiring.StatementRefund {
	return acquiring.StatementRefund{Amount: money.New(minor, code), Currency: code}
}

func paidRow(refunds ...acquiring.StatementRefund) acquiring.StatementInvoice {
	return acquiring.StatementInvoice{
		InvoiceID: reconcileInvoiceID, Status: acquiring.StatusSuccess,
		Amount: uah(4200), Currency: currency.UAH, CancelList: refunds,
	}
}

func reconcileOne(lp acquiring.LocalPayment, rows ...acquiring.StatementInvoice) *acquiring.Reconciliation {
	return acquiring.ReconcileStatement(rows, map[string]acquiring.LocalPayment{reconcileInvoiceID: lp})
}

func TestReconcileStatement_refundInAnotherCurrency(t *testing.T) {
	refunded := uah(4200)
	lp := acquiring.LocalPayment{Amount: uah(4200), Refunded: &refunded}

	rec := reconcileOne(lp, paidRow(refundOf(4200, currency.USD)))
	require.Len(t, rec.Mismatches, 1)
	assert.Equal(t, "refund", rec.Mismatches[0].Reason)
	assert.Equal(t, uah(0), rec.Mismatches[0].RemoteRefunded)

	// The rest adds up, and yet there is a refund that nobody knows of.
	rec = reconcileOne(lp, paidRow(refundOf(4200, currency.UAH), refundOf(1, currency.USD)))
	require.Len(t, rec.Mismatches, 1)
	assert.Equal(t, uah(4200), rec.Mismatches[0].RemoteRefunded)

	// The row built by hand has the code in Amount only.
	row := paidRow(acquiring.StatementRefund{Amount: money.New(4200, currency.USD)})
	row.Currency = 0
	require.Len(t, reconcileOne(lp, row).Mismatches, 1)

	// Without the row's currency that of the local record counts.
	row = paidRow(refundOf(4200, currency.USD))
	row.Currency, row.Amount.Code = 0, 0
	require.Len(t, reconcileOne(lp, row).Mismatches, 1)

	// Refunds without a code are in the currency of the invoice.
	assert.True(t, reconcileOne(lp, paidRow(refundOf(4200, 0))).Clean())
}

func TestReconcileStatement_localRefundInAnotherCurrency(t *testing.T) {
	usd, none := money.New(4200, currency.USD), money.New(0, currency.USD)
	require.Len(t, reconcileOne(acquiring.LocalPayment{Amount: uah(4200), Refunded: &usd},
		paidRow(refundOf(4200, currency.UAH))).Mismatches, 1)
	assert.True(t, reconcileOne(acquiring.LocalPayment{Amount: uah(4200), Refunded: &none}, paidRow()).Clean(),
		"nothing refunded is the same in any currency")
}

// Two's complement would make these sums 0 and -2.
func TestReconcileStatement_refundsOverflow(t *testing.T) {
	half := int64(math.MinInt64 / 2)
	none := uah(0)
	for _, refunds := range [][]acquiring.StatementRefund{
		{refundOf(math.MaxInt64, currency.UAH), refundOf(math.MaxInt64, currency.UAH), refundOf(2, currency.UAH)},
		{refundOf(half, currency.UAH), refundOf(half, currency.UAH), refundOf(half, currency.UAH), refundOf(half, currency.UAH)},
	} {
		rec := reconcileOne(acquiring.LocalPayment{Amount: uah(4200), Refunded: &none}, paidRow(refunds...))
		require.Len(t, rec.Mismatches, 1)
		assert.Equal(t, "refund", rec.Mismatches[0].Reason)
	}
	huge := uah(math.MaxInt64)
	rec := reconcileOne(acquiring.LocalPayment{Amount: uah(4200), Refunded: &huge},
		paidRow(refundOf(math.MaxInt64, currency.UAH), refundOf(1, currency.UAH)))
	require.Len(t, rec.Mismatches, 1, "a sum that does not fit equals nothing")
	assert.Equal(t, huge, rec.Mismatches[0].RemoteRefunded)
}

func TestReconcileStatement_severalRowsOfOneInvoice(t *testing.T) {
	row := func(status acquiring.ProcessingStatus, date string, minor int64) acquiring.StatementInvoice {
		return acquiring.StatementInvoice{
			InvoiceID: reconcileInvoiceID, Status: status, Date: date, Amount: uah(minor), Currency: currency.UAH,
		}
	}
	const (
		failure = acquiring.StatusFailure
		success = acquiring.StatusSuccess
		hold    = acquiring.StatusHold
		nine    = "2026-06-01T09:00:00Z"
		// Half past nine in UTC, although the text sorts after "10:".
		halfPast = "2026-06-01T12:30:00+03:00"
		ten      = "2026-06-01T10:00:00Z"
	)
	paid := acquiring.LocalPayment{Amount: uah(100), Status: success}
	for name, tc := range map[string]struct {
		rows  []acquiring.StatementInvoice
		clean bool
	}{
		"failed, then paid":                  {[]acquiring.StatementInvoice{row(success, ten, 100), row(failure, nine, 100)}, true},
		"the older row first":                {[]acquiring.StatementInvoice{row(failure, nine, 100), row(success, ten, 100)}, true},
		"a failed attempt takes no money":    {[]acquiring.StatementInvoice{row(failure, ten, 100), row(success, nine, 100)}, true},
		"held, then captured":                {[]acquiring.StatementInvoice{row(success, ten, 100), row(hold, nine, 200)}, true},
		"held in the later row":              {[]acquiring.StatementInvoice{row(hold, ten, 100), row(success, nine, 100)}, false},
		"zones are compared as moments":      {[]acquiring.StatementInvoice{row(hold, halfPast, 100), row(success, ten, 100)}, true},
		"no dates: the statement's order":    {[]acquiring.StatementInvoice{row(success, "", 100), row(hold, "", 100)}, true},
		"no dates, the other way":            {[]acquiring.StatementInvoice{row(hold, "", 100), row(success, "", 100)}, false},
		"one date unreadable":                {[]acquiring.StatementInvoice{row(success, "yesterday", 100), row(hold, ten, 100)}, true},
		"same moment: the statement's order": {[]acquiring.StatementInvoice{row(success, ten, 100), row(hold, ten, 100)}, true},
		"only failures":                      {[]acquiring.StatementInvoice{row(failure, ten, 100), row(failure, nine, 100)}, false},
		"the same row twice":                 {[]acquiring.StatementInvoice{row(success, ten, 100), row(success, ten, 100)}, true},
		"the paid amount differs":            {[]acquiring.StatementInvoice{row(success, ten, 90), row(failure, nine, 100)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			rec := reconcileOne(paid, tc.rows...)
			if tc.clean {
				assert.Empty(t, rec.Mismatches)
			} else {
				assert.Len(t, rec.Mismatches, 1, "one difference is reported once")
			}
		})
	}

	// A failed attempt gives way to a payment only.
	held := acquiring.LocalPayment{Amount: uah(100), Status: hold}
	rec := reconcileOne(held, row(failure, ten, 100), row(hold, nine, 100))
	require.Len(t, rec.Mismatches, 1)
	assert.Equal(t, "status", rec.Mismatches[0].Reason)
	assert.Equal(t, failure, rec.Mismatches[0].RemoteStatus)
	assert.Len(t, reconcileOne(held, row(hold, ten, 100), row(acquiring.StatusProcessing, nine, 100)).Mismatches, 1)
	assert.True(t, reconcileOne(paid, row(success, ten, 100), row(acquiring.StatusProcessing, nine, 100)).Clean())
	assert.Len(t, reconcileOne(paid, row(success, ten, 100), row("settled", nine, 100)).Mismatches, 1, "a status of the future")

	// Without a local record nothing is compared, so every row is shown.
	rec = acquiring.ReconcileStatement([]acquiring.StatementInvoice{row(success, ten, 100), row(failure, nine, 100)}, nil)
	assert.Len(t, rec.OnlyRemote, 2)
}

func TestReconcileStatement_twoPaidRowsOfOneInvoice(t *testing.T) {
	const nine, ten, eleven = "2026-06-01T09:00:00Z", "2026-06-01T10:00:00Z", "2026-06-01T11:00:00Z"
	paid := func(date string, minor int64, refunds ...acquiring.StatementRefund) acquiring.StatementInvoice {
		return acquiring.StatementInvoice{
			InvoiceID: reconcileInvoiceID, Status: acquiring.StatusSuccess, Date: date,
			Amount: uah(minor), Currency: currency.UAH, CancelList: refunds,
		}
	}
	local := func(minor, refunded int64) acquiring.LocalPayment {
		r := uah(refunded)

		return acquiring.LocalPayment{Amount: uah(minor), Status: acquiring.StatusSuccess, Refunded: &r}
	}
	extra := func(minor int64) acquiring.Mismatch {
		return acquiring.Mismatch{
			InvoiceID: reconcileInvoiceID, Reason: "extra", LocalAmount: uah(100), RemoteAmount: uah(minor),
			LocalStatus: acquiring.StatusSuccess, RemoteStatus: acquiring.StatusSuccess,
		}
	}
	refund := refundOf(100, currency.UAH)

	assert.Equal(t, []acquiring.Mismatch{extra(4200)}, reconcileOne(local(100, 0), paid(ten, 100), paid(nine, 4200)).Mismatches)
	assert.Equal(t, []acquiring.Mismatch{extra(4200)}, reconcileOne(local(100, 0), paid(ten, 4200), paid(nine, 100)).Mismatches,
		"the row that the local record has is not the extra one")
	assert.Equal(t, []acquiring.Mismatch{extra(100)}, reconcileOne(local(100, 0), paid(ten, 100), paid(nine, 100)).Mismatches)
	assert.Equal(t, []acquiring.Mismatch{extra(100), extra(100)},
		reconcileOne(local(100, 0), paid(eleven, 100), paid(ten, 100), paid(nine, 100)).Mismatches, "one for each")

	// Neither is the local one: the newest is compared.
	rec := reconcileOne(local(100, 0), paid(ten, 200), paid(nine, 300))
	require.Len(t, rec.Mismatches, 2)
	assert.Equal(t, "amount", rec.Mismatches[0].Reason)
	assert.Equal(t, uah(200), rec.Mismatches[0].RemoteAmount)
	assert.Equal(t, extra(300), rec.Mismatches[1])

	rec = reconcileOne(local(100, 0), paid(nine, 300), paid(ten, 200))
	require.Len(t, rec.Mismatches, 2)
	assert.Equal(t, uah(200), rec.Mismatches[0].RemoteAmount, "by date, whatever the order")
	assert.Equal(t, extra(300), rec.Mismatches[1])
	rec = reconcileOne(local(100, 0), paid("", 200), paid("", 300))
	require.Len(t, rec.Mismatches, 2)
	assert.Equal(t, uah(200), rec.Mismatches[0].RemoteAmount, "without dates the first one")

	// The refunds of both rows count.
	rec = reconcileOne(local(100, 0), paid(ten, 100), paid(nine, 100, refund))
	require.Len(t, rec.Mismatches, 2)
	assert.Equal(t, "refund", rec.Mismatches[0].Reason)
	assert.Equal(t, uah(100), rec.Mismatches[0].RemoteRefunded)
	assert.Equal(t, extra(100), rec.Mismatches[1])
	assert.Equal(t, []acquiring.Mismatch{extra(100)},
		reconcileOne(local(100, 200), paid(ten, 100, refund), paid(nine, 100, refund)).Mismatches)

	// The same row twice is one row, wherever it stands and with its refunds.
	assert.True(t, reconcileOne(local(100, 100), paid(ten, 100, refund), paid(ten, 100, refund)).Clean())
	rec = reconcileOne(local(100, 0), paid(ten, 100), paid(nine, 300), paid(ten, 100))
	assert.Equal(t, []acquiring.Mismatch{extra(300)}, rec.Mismatches)
}

// The statement has no "reversed": a paid row with its whole amount
// returned is what it says instead.
func TestReconcileStatement_reversedLocally(t *testing.T) {
	reversed := acquiring.LocalPayment{Amount: uah(4200), Status: acquiring.ProcessingStatus(acquiring.InvoiceReversed)}
	assert.True(t, reconcileOne(reversed, paidRow(refundOf(4000, currency.UAH), refundOf(200, currency.UAH))).Clean())

	failed := paidRow(refundOf(4200, currency.UAH))
	failed.Status = acquiring.StatusFailure
	for name, row := range map[string]acquiring.StatementInvoice{
		"a part returned":    paidRow(refundOf(4199, currency.UAH)),
		"nothing returned":   paidRow(),
		"another currency":   paidRow(refundOf(4200, currency.USD)),
		"more than was paid": paidRow(refundOf(4201, currency.UAH)),
		"not a paid row":     failed,
		"two currencies":     paidRow(refundOf(4200, currency.UAH), refundOf(100, currency.USD)),
	} {
		rec := reconcileOne(reversed, row)
		require.Len(t, rec.Mismatches, 1, name)
		assert.Equal(t, "status", rec.Mismatches[0].Reason)
	}
}

// An amount of zero with no refunds is not a reversed payment.
func TestReconcileStatement_reversedNeedsARefund(t *testing.T) {
	row := paidRow()
	row.Amount.Minor = 0
	rec := reconcileOne(acquiring.LocalPayment{
		Amount: uah(0), Status: acquiring.ProcessingStatus(acquiring.InvoiceReversed),
	}, row)
	require.Len(t, rec.Mismatches, 1)
	assert.Equal(t, "status", rec.Mismatches[0].Reason)
}

// A currency that one side does not state is not compared, but two refunds
// in different currencies are never one sum.
func TestReconcileStatement_refundsWithoutACurrency(t *testing.T) {
	local := acquiring.LocalPayment{Amount: money.New(4200, 0), Refunded: &money.Money{Minor: 500}}
	assert.True(t, reconcileOne(local, paidRow(refundOf(500, currency.UAH))).Clean())

	row := paidRow(refundOf(200, currency.UAH), refundOf(300, currency.USD))
	row.Currency, row.Amount.Code = 0, 0
	rec := reconcileOne(local, row)
	require.Len(t, rec.Mismatches, 1)
	assert.Equal(t, "refund", rec.Mismatches[0].Reason)

	row.CancelList = []acquiring.StatementRefund{refundOf(200, currency.UAH), refundOf(300, currency.UAH)}
	assert.True(t, reconcileOne(local, row).Clean())
	local.Refunded = &money.Money{Minor: 500, Code: currency.UAH}
	assert.True(t, reconcileOne(local, row).Clean())
}
