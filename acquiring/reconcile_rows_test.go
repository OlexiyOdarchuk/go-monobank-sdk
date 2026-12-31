package acquiring_test

import (
	"math"
	"slices"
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
	assert.Equal(t, rec.Mismatches, reconcileOne(acquiring.LocalPayment{Amount: uah(4200), Refunded: &huge},
		paidRow(refundOf(1, currency.UAH), refundOf(math.MaxInt64, currency.UAH))).Mismatches, "in the other order")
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
		"failed, then paid":               {[]acquiring.StatementInvoice{row(success, ten, 100), row(failure, nine, 100)}, true},
		"the older row first":             {[]acquiring.StatementInvoice{row(failure, nine, 100), row(success, ten, 100)}, true},
		"a failed attempt takes no money": {[]acquiring.StatementInvoice{row(failure, ten, 100), row(success, nine, 100)}, true},
		"held, then captured":             {[]acquiring.StatementInvoice{row(success, ten, 100), row(hold, nine, 200)}, true},
		"held in the later row":           {[]acquiring.StatementInvoice{row(hold, ten, 100), row(success, nine, 100)}, false},
		"zones are compared as moments":   {[]acquiring.StatementInvoice{row(hold, halfPast, 100), row(success, ten, 100)}, true},
		"held, no dates":                  {[]acquiring.StatementInvoice{row(success, "", 100), row(hold, "", 100)}, false},
		"held, no dates, the other way":   {[]acquiring.StatementInvoice{row(hold, "", 100), row(success, "", 100)}, false},
		"the paid date unreadable":        {[]acquiring.StatementInvoice{row(success, "yesterday", 100), row(hold, ten, 100)}, false},
		"the held date unreadable":        {[]acquiring.StatementInvoice{row(success, ten, 100), row(hold, "yesterday", 100)}, false},
		"held in year 1":                  {[]acquiring.StatementInvoice{row(success, ten, 100), row(hold, "0001-01-01T00:00:00Z", 100)}, false},
		"held at the same moment":         {[]acquiring.StatementInvoice{row(success, ten, 100), row(hold, ten, 100)}, false},
		"held a second before":            {[]acquiring.StatementInvoice{row(success, ten, 100), row(hold, "2026-06-01T09:59:59Z", 100)}, true},
		"failed, no dates":                {[]acquiring.StatementInvoice{row(failure, "", 100), row(success, "", 100)}, true},
		"only failures":                   {[]acquiring.StatementInvoice{row(failure, ten, 100), row(failure, nine, 100)}, false},
		"the same row twice":              {[]acquiring.StatementInvoice{row(success, ten, 100), row(success, ten, 100)}, true},
		"the paid amount differs":         {[]acquiring.StatementInvoice{row(success, ten, 90), row(failure, nine, 100)}, false},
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
	assert.Equal(t, uah(200), rec.Mismatches[0].RemoteAmount, "without dates the lower amount")
	assert.Equal(t, rec.Mismatches, reconcileOne(local(100, 0), paid("", 300), paid("", 200)).Mismatches)
	assert.Equal(t, rec.Mismatches, reconcileOne(local(100, 0), paid(ten, 300), paid(ten, 200)).Mismatches, "so with the same date")
	rec = reconcileOne(local(100, 0), paid("", 200), paid(nine, 300))
	require.Len(t, rec.Mismatches, 2)
	assert.Equal(t, uah(300), rec.Mismatches[0].RemoteAmount, "a row with a date before one without")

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

// A row that a paid one explains is not compared, but its refunds are not
// lost with it.
func TestReconcileStatement_refundOfAnExplainedRow(t *testing.T) {
	const nine, ten, eleven = "2026-06-01T09:00:00Z", "2026-06-01T10:00:00Z", "2026-06-01T11:00:00Z"
	row := func(status acquiring.ProcessingStatus, date string, refunds ...acquiring.StatementRefund) acquiring.StatementInvoice {
		return acquiring.StatementInvoice{
			InvoiceID: reconcileInvoiceID, Status: status, Date: date, Amount: uah(100), Currency: currency.UAH, CancelList: refunds,
		}
	}
	local := func(refunded int64) acquiring.LocalPayment {
		r := uah(refunded)

		return acquiring.LocalPayment{Amount: uah(100), Status: acquiring.StatusSuccess, Refunded: &r}
	}
	mismatch := func(local, remote int64) []acquiring.Mismatch {
		return []acquiring.Mismatch{{
			InvoiceID: reconcileInvoiceID, Reason: "refund", LocalRefunded: uah(local), RemoteRefunded: uah(remote),
		}}
	}
	r, later := refundOf(100, currency.UAH), refundOf(100, currency.UAH)
	later.Date = ten

	for _, status := range []acquiring.ProcessingStatus{acquiring.StatusHold, acquiring.StatusProcessing, acquiring.StatusFailure} {
		paid := row(acquiring.StatusSuccess, ten)
		assert.Equal(t, mismatch(0, 100), reconcileOne(local(0), paid, row(status, nine, r)).Mismatches, status)
		assert.Equal(t, mismatch(100, 100), reconcileOne(local(100), paid, row(status, nine, r)).Mismatches,
			"the paid row does not have it, whatever the sum")

		paid = row(acquiring.StatusSuccess, ten, r)
		assert.True(t, reconcileOne(local(100), paid, row(status, nine, r)).Clean(), "the same refund in both rows is one")
		assert.True(t, reconcileOne(local(100), paid, row(status, nine)).Clean())
		assert.Equal(t, mismatch(100, 200), reconcileOne(local(100), paid, row(status, nine, later)).Mismatches)
		assert.Equal(t, mismatch(100, 200), reconcileOne(local(100), paid, row(status, nine, r, r)).Mismatches, "one of the two is missing")
	}
	assert.Equal(t, mismatch(0, 100), reconcileOne(local(0), row(acquiring.StatusSuccess, eleven),
		row(acquiring.StatusHold, ten, r), row(acquiring.StatusProcessing, nine, r)).Mismatches, "one refund, seen in two rows")

	unknown := local(0)
	unknown.Refunded = nil
	assert.Equal(t, mismatch(0, 100), reconcileOne(unknown, row(acquiring.StatusSuccess, ten), row(acquiring.StatusHold, nine, r)).Mismatches)
}

func TestReconcileStatement_holdBetweenTwoPaidRows(t *testing.T) {
	row := func(status acquiring.ProcessingStatus, date string) acquiring.StatementInvoice {
		return acquiring.StatementInvoice{InvoiceID: reconcileInvoiceID, Status: status, Date: date, Amount: uah(100), Currency: currency.UAH}
	}
	newest := row(acquiring.StatusSuccess, "2026-06-01T11:00:00Z")
	hold := row(acquiring.StatusHold, "2026-06-01T10:00:00Z")
	oldest := row(acquiring.StatusSuccess, "2026-06-01T09:00:00Z")
	lp := acquiring.LocalPayment{Amount: uah(100), Status: acquiring.StatusSuccess}
	for _, rows := range [][]acquiring.StatementInvoice{{newest, hold, oldest}, {oldest, hold, newest}} {
		rec := reconcileOne(lp, rows...)
		require.Len(t, rec.Mismatches, 1, "the newer paid row explains the hold")
		assert.Equal(t, "extra", rec.Mismatches[0].Reason)
	}
}

// The statement has no "reversed": a paid row with its whole amount
// returned is what it says instead.
func TestReconcileStatement_reversedLocally(t *testing.T) {
	reversed := func(refunded int64) acquiring.LocalPayment {
		r := uah(refunded)

		return acquiring.LocalPayment{Amount: uah(4200), Status: acquiring.ProcessingStatus(acquiring.InvoiceReversed), Refunded: &r}
	}
	reasons := func(lp acquiring.LocalPayment, row acquiring.StatementInvoice) (out []string) {
		for _, m := range reconcileOne(lp, row).Mismatches {
			out = append(out, m.Reason)
		}

		return out
	}
	whole := paidRow(refundOf(4000, currency.UAH), refundOf(200, currency.UAH))
	assert.True(t, reconcileOne(reversed(4200), whole).Clean())
	unknown := reversed(0)
	unknown.Refunded = nil
	assert.Equal(t, []string{"refund"}, reasons(unknown, whole), "the status fits, the refund is not known")

	failed := paidRow(refundOf(4200, currency.UAH))
	failed.Status = acquiring.StatusFailure
	for name, tc := range map[string]struct {
		refunded int64
		row      acquiring.StatementInvoice
		want     []string
	}{
		"a part returned":    {4199, paidRow(refundOf(4199, currency.UAH)), []string{"status"}},
		"nothing returned":   {0, paidRow(), []string{"status"}},
		"another currency":   {4200, paidRow(refundOf(4200, currency.USD)), []string{"status", "refund"}},
		"more than was paid": {4201, paidRow(refundOf(4201, currency.UAH)), []string{"status"}},
		"not a paid row":     {4200, failed, []string{"status"}},
		"two currencies":     {4200, paidRow(refundOf(4200, currency.UAH), refundOf(100, currency.USD)), []string{"status", "refund"}},
	} {
		assert.Equal(t, tc.want, reasons(reversed(tc.refunded), tc.row), name)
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

// Two equal rows are one row that the statement repeats only if their date can
// be read: without one they may be two payments (#640).
func TestReconcileStatement_equalRowsWithoutADate(t *testing.T) {
	const ten = "2026-06-01T10:00:00Z"
	row := func(status acquiring.ProcessingStatus, date string) acquiring.StatementInvoice {
		return acquiring.StatementInvoice{InvoiceID: reconcileInvoiceID, Status: status, Date: date, Amount: uah(100), Currency: currency.UAH}
	}
	const (
		paid    = acquiring.StatusSuccess
		hold    = acquiring.StatusHold
		failure = acquiring.StatusFailure
	)
	type rows = []acquiring.StatementInvoice
	for name, tc := range map[string]struct {
		local acquiring.ProcessingStatus
		rows  rows
		want  []string // the reasons
	}{
		"a date":                    {paid, rows{row(paid, ten), row(paid, ten)}, nil},
		"the moment in two zones":   {paid, rows{row(paid, ten), row(paid, "2026-06-01T13:00:00+03:00")}, nil},
		"the moment with zeros":     {paid, rows{row(paid, ten), row(paid, "2026-06-01T10:00:00.000Z")}, nil},
		"another moment":            {paid, rows{row(paid, ten), row(paid, "2026-06-01T10:00:00+03:00")}, []string{"extra"}},
		"no date":                   {paid, rows{row(paid, ""), row(paid, "")}, []string{"extra"}},
		"no date, three":            {paid, rows{row(paid, ""), row(paid, ""), row(paid, "")}, []string{"extra", "extra"}},
		"an unreadable date":        {paid, rows{row(paid, "yesterday"), row(paid, "yesterday")}, []string{"extra"}},
		"a date without a zone":     {paid, rows{row(paid, "2026-06-01T10:00:00"), row(paid, "2026-06-01T10:00:00")}, []string{"extra"}},
		"one with a date":           {paid, rows{row(paid, ten), row(paid, "")}, []string{"extra"}},
		"two with a date, one not":  {paid, rows{row(paid, ten), row(paid, ""), row(paid, ten)}, []string{"extra"}},
		"two of each":               {paid, rows{row(paid, ""), row(paid, ten), row(paid, ""), row(paid, ten)}, []string{"extra", "extra"}},
		"holds without a date":      {hold, rows{row(hold, ""), row(hold, "")}, nil},
		"failures without a date":   {failure, rows{row(failure, ""), row(failure, "")}, nil},
		"failures of another state": {paid, rows{row(failure, ""), row(failure, "")}, []string{"status"}},
		"paid after failures":       {paid, rows{row(paid, ""), row(failure, ""), row(failure, "")}, nil},
		"paid after holds":          {paid, rows{row(paid, ""), row(hold, ""), row(hold, "")}, []string{"status"}},
		"year 1":                    {paid, rows{row(paid, "0001-01-01T00:00:00Z"), row(paid, "0001-01-01T00:00:00Z")}, []string{"extra"}},
		"year 1 in another zone":    {paid, rows{row(paid, "0001-01-01T00:00:00+02:00"), row(paid, "0001-01-01T00:00:00+02:00")}, []string{"extra"}},
	} {
		var got []string
		for _, m := range reconcileOne(acquiring.LocalPayment{Amount: uah(100), Status: tc.local}, tc.rows...).Mismatches {
			got = append(got, m.Reason)
		}
		assert.Equal(t, tc.want, got, name)
	}
}

// Each hold row without a date stands for itself, and so do its refunds.
func TestReconcileStatement_refundsOfEqualHoldsWithoutADate(t *testing.T) {
	row := acquiring.StatementInvoice{
		InvoiceID: reconcileInvoiceID, Status: acquiring.StatusHold, Amount: uah(100), Currency: currency.UAH,
		CancelList: []acquiring.StatementRefund{refundOf(40, currency.UAH)},
	}
	local := func(refunded int64) acquiring.LocalPayment {
		r := uah(refunded)

		return acquiring.LocalPayment{Amount: uah(100), Status: acquiring.StatusHold, Refunded: &r}
	}
	assert.True(t, reconcileOne(local(80), row, row).Clean())
	assert.Equal(t, []acquiring.Mismatch{{
		InvoiceID: reconcileInvoiceID, Reason: "refund", LocalRefunded: uah(40), RemoteRefunded: uah(80),
	}}, reconcileOne(local(40), row, row).Mismatches)
}

// Rows without a local record follow the same rule for copies.
func TestReconcileStatement_copiesInOnlyRemote(t *testing.T) {
	const nine, ten = "2026-06-01T09:00:00Z", "2026-06-01T10:00:00Z"
	row := func(id, date string, refunds ...acquiring.StatementRefund) acquiring.StatementInvoice {
		return acquiring.StatementInvoice{InvoiceID: id, Status: acquiring.StatusSuccess, Date: date, Amount: uah(100), CancelList: refunds}
	}
	none, bad, year1 := row("a", ""), row("a", "yesterday"), row("a", "0001-01-01T00:00:00Z")
	refunded := row("a", ten, refundOf(1, currency.UAH))
	type rows = []acquiring.StatementInvoice
	assert.Equal(t,
		rows{row("a", ten), none, row("b", ten), row("a", nine), refunded, none, bad, bad, year1, year1},
		acquiring.ReconcileStatement(rows{
			row("a", ten), none, row("b", ten), row("a", ten), row("a", nine), refunded, none, row("b", ten), refunded, bad, bad, year1, year1,
		}, nil).OnlyRemote)
}

// The order of the statement does not matter.
func TestReconcileStatement_orderOfRows(t *testing.T) {
	var pool []acquiring.StatementInvoice
	for _, status := range []acquiring.ProcessingStatus{acquiring.StatusSuccess, acquiring.StatusHold, acquiring.StatusFailure} {
		for _, date := range []string{"", "2026-06-01T09:00:00Z", "2026-06-01T10:00:00Z"} {
			for _, amount := range []money.Money{uah(100), uah(200), money.New(200, currency.USD)} {
				pool = append(pool, acquiring.StatementInvoice{
					InvoiceID: reconcileInvoiceID, Status: status, Date: date, Amount: amount, Currency: amount.Code,
				})
			}
		}
	}
	a, b := refundOf(40, currency.UAH), refundOf(60, currency.USD)
	for _, refunds := range [][]acquiring.StatementRefund{{a}, {b}, {a, b}, {b, a}} {
		pool = append(pool, paidRow(refunds...))
	}
	lp := acquiring.LocalPayment{Amount: uah(100), Status: acquiring.StatusSuccess}
	for _, a := range pool {
		for _, b := range pool {
			for _, c := range pool {
				// No testify here: these are some thirty thousand cases.
				want := reconcileOne(lp, a, b, c).Mismatches
				for _, rows := range [][]acquiring.StatementInvoice{{c, b, a}, {b, a, c}} {
					if got := reconcileOne(lp, rows...).Mismatches; !slices.Equal(want, got) {
						t.Fatalf("%v %v %v: %v, in another order %v", a, b, c, want, got)
					}
				}
			}
		}
	}
}

// The dates of the refunds are moments too.
func TestReconcileStatement_copiesInTwoZones(t *testing.T) {
	refund, same := refundOf(40, currency.UAH), refundOf(40, currency.UAH)
	refund.Date, same.Date = "2026-06-02T10:00:00Z", "2026-06-02T13:00:00+03:00"
	first, second := paidRow(refund), paidRow(same)
	first.Date, second.Date = "2026-06-01T10:00:00Z", "2026-06-01T13:00:00+03:00"
	refunded := uah(40)
	assert.True(t, reconcileOne(acquiring.LocalPayment{Amount: uah(4200), Refunded: &refunded}, first, second).Clean())
	assert.Equal(t, []acquiring.StatementInvoice{second},
		acquiring.ReconcileStatement([]acquiring.StatementInvoice{second, first}, nil).OnlyRemote, "the first as it is")
	assert.Equal(t, "2026-06-02T13:00:00+03:00", second.CancelList[0].Date)

	hold := first
	hold.Status, hold.Date = acquiring.StatusHold, "2026-06-01T09:00:00Z"
	assert.True(t, reconcileOne(acquiring.LocalPayment{Amount: uah(4200), Refunded: &refunded}, second, hold).Clean(),
		"the refund of an explained row is that of the paid one")
}

// An empty cancelList says the same as none.
func TestReconcileStatement_copiesWithAndWithoutACancelList(t *testing.T) {
	row := acquiring.StatementInvoice{
		InvoiceID: "inv-1", Date: "2026-05-13T10:00:00Z", Status: acquiring.StatusSuccess, Amount: uah(4200), Currency: currency.UAH,
	}
	empty := row
	empty.CancelList = []acquiring.StatementRefund{}
	rows := []acquiring.StatementInvoice{row, empty}

	rec := acquiring.ReconcileStatement(rows, map[string]acquiring.LocalPayment{"inv-1": {Amount: uah(4200)}})
	assert.True(t, rec.Clean(), "%+v", rec)
	assert.Len(t, acquiring.ReconcileStatement(rows, nil).OnlyRemote, 1)
}

// Without a local status only a paid or a failed row can be a clean match: in the
// other two the money has not been taken yet.
func TestReconcileStatement_rowInProgressWithoutALocalStatus(t *testing.T) {
	unknown := acquiring.LocalPayment{Amount: uah(100)}
	row := func(status acquiring.ProcessingStatus, date string) acquiring.StatementInvoice {
		return acquiring.StatementInvoice{
			InvoiceID: reconcileInvoiceID, Status: status, Date: date, Amount: uah(100), Currency: currency.UAH,
		}
	}
	const nine, ten = "2026-06-01T09:00:00Z", "2026-06-01T10:00:00Z"
	for _, status := range []acquiring.ProcessingStatus{acquiring.StatusHold, acquiring.StatusProcessing} {
		rec := reconcileOne(unknown, row(status, ten))
		assert.False(t, rec.Clean(), status)
		assert.Equal(t, []acquiring.Mismatch{{
			InvoiceID: reconcileInvoiceID, Reason: "status", RemoteStatus: status,
		}}, rec.Mismatches)

		known := acquiring.LocalPayment{Amount: uah(100), Status: status}
		assert.True(t, reconcileOne(known, row(status, ten)).Clean(), status)
		// The paid row explains the one from before it.
		assert.True(t, reconcileOne(unknown, row(status, nine), row(acquiring.StatusSuccess, ten)).Clean(), status)
	}
	for _, status := range []acquiring.ProcessingStatus{acquiring.StatusSuccess, acquiring.StatusFailure, "settled"} {
		assert.True(t, reconcileOne(unknown, row(status, ten)).Clean(), status)
	}
}
