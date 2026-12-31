package monobank_test

import (
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// rowErrorsIn returns the index of each RowError in err, not looking into one.
func rowErrorsIn(err error) (out []int) {
	switch e := err.(type) { //nolint:errorlint // walks the tree itself
	case *monobank.RowError:
		return []int{e.Index}
	case interface{ Unwrap() []error }:
		for _, next := range e.Unwrap() {
			out = append(out, rowErrorsIn(next)...)
		}
	case interface{ Unwrap() error }:
		return rowErrorsIn(e.Unwrap())
	}

	return out
}

// walkedRows counts the rows and the RowErrors, each given by itself.
func walkedRows[T any](t *testing.T, seq iter.Seq2[T, error]) (rows int, err error) {
	t.Helper()
	var all []error
	for _, err := range seq {
		if err == nil {
			rows++

			continue
		}
		_, ok := err.(*monobank.RowError) //nolint:errorlint // by itself
		require.True(t, ok, "%v", err)
		all = append(all, err)
	}

	return rows, errors.Join(all...)
}

// In every list a row that cannot be read is an error with its number, and the
// other rows come.
func TestLists_unreadableRows(t *testing.T) {
	const (
		at    = "1700000100"
		iban  = "UA293220010000026000000000001"
		value = "UA48150000999"
	)
	var body string
	hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	opts := []monobank.Option{monobank.WithBaseURL("https://bank.example"), monobank.WithHTTPClient(hc)}
	from := time.Unix(1700000000, 0)
	to := from.Add(time.Hour)
	per, biz, acq, ob := personal.New("tok", opts...), business.New("tok", opts...), acquiring.New("tok", opts...), openbanking.New(opts...)
	corp, err := corporate.New(publicMaker{}, opts...)
	require.NoError(t, err)
	parts, err := installment.New("store", "secret", installment.WithBaseURL("https://bank.example"), installment.WithHTTPClient(hc))
	require.NoError(t, err)
	account := openbanking.AccountOptions{ConsentID: "c1"}
	statement := openbanking.TransactionsOptions{AccountOptions: account, BookingStatus: openbanking.BookingBoth}
	subscriptions := acquiring.SubscriptionListOptions{DateFrom: from}
	payments := acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: from}

	const (
		tx           = `{"id":"%","time":` + at + `,"amount":1}`
		badTx        = `{"id":"%","time":` + at + `,"amount":"` + value + `"}`
		subscription = `{"subscriptionId":"%","status":"active","amount":1}`
		charge       = `{"status":"success","amount":1,"ccy":980,"chargedAt":"2026-01-01T00:00:0%Z"}`
		pagination   = `,"pagination":{"currentPage":1,"totalPages":1}}`
	)
	for name, tc := range map[string]struct {
		before, good, bad, after string // % in good and bad is the number of the row
		sentinel                 error
		call                     func(context.Context) (int, error)
	}{
		"bank.Rates": {"[", `{"currencyCodeA":840,"currencyCodeB":980}`, `{"currencyCodeA":["` + value + `"],"currencyCodeB":980}`, "]", nil,
			func(ctx context.Context) (int, error) { out, err := bank.New(opts...).Rates(ctx); return len(out), err }},
		"personal.Transactions": {"[", tx, badTx, "]", bank.ErrStatementRowsUnreadable,
			func(ctx context.Context) (int, error) {
				out, err := per.Transactions(ctx, "0", from, to)
				return len(out), err
			}},
		"personal.TransactionsRange": {"[", tx, badTx, "]", bank.ErrStatementRowsUnreadable,
			func(ctx context.Context) (int, error) {
				out, err := per.TransactionsRange(ctx, "0", from, to)
				return len(out), err
			}},
		"personal.TransactionsRangeIter": {"[", tx, badTx, "]", bank.ErrStatementRowsUnreadable,
			func(ctx context.Context) (int, error) {
				return walkedRows(t, per.TransactionsRangeIter(ctx, "0", from, to))
			}},
		"corporate.Transactions": {"[", tx, badTx, "]", bank.ErrStatementRowsUnreadable,
			func(ctx context.Context) (int, error) {
				out, err := corp.Transactions(ctx, "r", "0", from, to)
				return len(out), err
			}},
		"corporate.TransactionsRange": {"[", tx, badTx, "]", bank.ErrStatementRowsUnreadable,
			func(ctx context.Context) (int, error) {
				out, err := corp.TransactionsRange(ctx, "r", "0", from, to)
				return len(out), err
			}},
		"corporate.TransactionsRangeIter": {"[", tx, badTx, "]", bank.ErrStatementRowsUnreadable,
			func(ctx context.Context) (int, error) {
				return walkedRows(t, corp.TransactionsRangeIter(ctx, "r", "0", from, to))
			}},
		"corporate.Grants": {`{"grants":[`, `{"name":"%"}`, `["` + value + `"]`, "]}", corporate.ErrGrantsUnreadable,
			func(ctx context.Context) (int, error) {
				out, err := corp.Grants(ctx, 0, "")
				return len(out.Grants), err
			}},
		"corporate.GrantsIter": {`{"grants":[`, `{"name":"%"}`, `["` + value + `"]`, "]}", corporate.ErrGrantsUnreadable,
			func(ctx context.Context) (int, error) { return walkedRows(t, corp.GrantsIter(ctx)) }},
		"business.Statement": {"[", tx, badTx, "]", nil,
			func(ctx context.Context) (int, error) {
				out, err := biz.Statement(ctx, iban, from, to, "", 0)
				return len(out), err
			}},
		"business.StatementAll": {"[", tx, badTx, "]", nil,
			func(ctx context.Context) (int, error) { return walkedRows(t, biz.StatementAll(ctx, iban, from, to, 0)) }},
		"business.Accounts": {"[", `{"iban":"%","currency":980,"balance":1}`, `{"iban":"%","currency":980,"balance":"` + value + `"}`, "]", nil,
			func(ctx context.Context) (int, error) { out, err := biz.Accounts(ctx); return len(out), err }},
		"business.AccountBalances": {"[", `{"date":"2026-01-0%","balance":1}`, `{"date":"2026-01-0%","balance":"` + value + `"}`, "]", nil,
			func(ctx context.Context) (int, error) {
				out, err := biz.AccountBalances(ctx, iban, "2026-01-01", "2026-01-31")
				return len(out), err
			}},
		"business.Contacts": {`{"hasMore":false,"contacts":[`, `{"id":"%"}`, `{"id":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) {
				out, err := biz.Contacts(ctx, 0, 0)
				return len(out.Contacts), err
			}},
		"business.ContactsAll": {`{"hasMore":false,"contacts":[`, `{"id":"%"}`, `{"id":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { return walkedRows(t, biz.ContactsAll(ctx, 0)) }},
		"business.SearchContacts": {`{"hasMore":false,"contacts":[`, `{"id":"%"}`, `{"id":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) {
				out, err := biz.SearchContacts(ctx, "query", 0, 0)
				return len(out.Contacts), err
			}},
		"business.SearchContactsAll": {`{"hasMore":false,"contacts":[`, `{"id":"%"}`, `{"id":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { return walkedRows(t, biz.SearchContactsAll(ctx, "query", 0)) }},
		"business.SalaryRegistryTypes": {"[", `{"alias":"%"}`, `{"alias":["` + value + `"]}`, "]", nil,
			func(ctx context.Context) (int, error) { out, err := biz.SalaryRegistryTypes(ctx); return len(out), err }},
		"business.SearchSalaryRegistryRecipients": {`{"registryState":"SAVED","recipients":[`, `{"inn":"%"}`, `{"inn":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) {
				out, err := biz.SearchSalaryRegistryRecipients(ctx, &business.SearchSalaryRegistryRecipientRequest{RegistryReference: "r", INN: "3096889974"})
				return len(out.Recipients), err
			}},
		"acquiring.Statement": {`{"list":[`, `{"invoiceId":"%","status":"success","amount":1,"ccy":980}`, `{"invoiceId":"%","status":"success","amount":"` + value + `","ccy":980}`, "]}", nil,
			func(ctx context.Context) (int, error) {
				out, err := acq.Statement(ctx, from, to, "")
				return len(out), err
			}},
		"acquiring.Wallet": {`{"wallet":[`, `{"cardToken":"%","maskedPan":"4*1"}`, `{"cardToken":"` + value + `"}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.Wallet(ctx, ""); return len(out), err }},
		"acquiring.SubscriptionList": {`{"list":[`, subscription, `{"subscriptionId":"%","status":"active","amount":"` + value + `"}`, "]" + pagination, nil,
			func(ctx context.Context) (int, error) {
				out, err := acq.SubscriptionList(ctx, subscriptions)
				return len(out.List), err
			}},
		"acquiring.SubscriptionListAll": {`{"list":[`, subscription, `{"subscriptionId":"%","status":"active","amount":"` + value + `"}`, "]" + pagination, nil,
			func(ctx context.Context) (int, error) {
				return walkedRows(t, acq.SubscriptionListAll(ctx, subscriptions))
			}},
		"acquiring.SubscriptionPayments": {`{"payments":[`, charge, `{"status":"` + value + `","amount":1}`, "]" + pagination, nil,
			func(ctx context.Context) (int, error) {
				out, err := acq.SubscriptionPayments(ctx, payments)
				return len(out.Payments), err
			}},
		"acquiring.SubscriptionPaymentsAll": {`{"payments":[`, charge, `{"status":"` + value + `","amount":1}`, "]" + pagination, nil,
			func(ctx context.Context) (int, error) {
				return walkedRows(t, acq.SubscriptionPaymentsAll(ctx, payments))
			}},
		"acquiring.Employees": {`{"list":[`, `{"id":"%"}`, `{"id":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.Employees(ctx); return len(out), err }}, //nolint:staticcheck // still a list
		"acquiring.Submerchants": {`{"list":[`, `{"code":"%"}`, `{"code":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.Submerchants(ctx); return len(out), err }},
		"acquiring.QRList": {`{"list":[`, `{"qrId":"%"}`, `{"qrId":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.QRList(ctx); return len(out), err }},
		"acquiring.SplitReceivers": {`{"list":[`, `{"id":"%"}`, `{"id":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.SplitReceivers(ctx); return len(out), err }},
		"acquiring.Terminals": {`{"list":[`, `{"code":"%"}`, `{"code":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.Terminals(ctx); return len(out), err }},
		"acquiring.MonoPayKeyList": {`{"result":[`, `{"keyId":"%"}`, `{"keyId":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.MonoPayKeyList(ctx); return len(out), err }},
		"acquiring.FiscalChecks": {`{"checks":[`, `{"id":"%"}`, `{"id":["` + value + `"]}`, "]}", nil,
			func(ctx context.Context) (int, error) { out, err := acq.FiscalChecks(ctx, "i"); return len(out), err }},
		"acquiring.InvoiceStatus, refunds": {`{"invoiceId":"i","status":"success","amount":9,"ccy":980,"cancelList":[`, `{"status":"success","amount":1,"ccy":980}`,
			`{"status":"success","amount":"` + value + `"}`, "]}", nil,
			func(ctx context.Context) (int, error) {
				out, err := acq.InvoiceStatus(ctx, "i")
				return len(out.CancelList), err
			}},
		"openbanking.Accounts": {`{"accounts":[`, `{"resourceId":"%"}`, `{"iban":"` + value + `"}`, "]}", openbanking.ErrUnreadableRow,
			func(ctx context.Context) (int, error) {
				out, err := ob.Accounts(ctx, openbanking.AccountsOptions{AccountOptions: account})
				return len(out), err
			}},
		"openbanking.Balances": {`{"account":{},"balances":[`, `{"balanceAmount":{"currency":"UAH","amount":"%"}}`, `{"balanceAmount":{"currency":"UAH","amount":"` + value + `"}}`, "]}", openbanking.ErrUnreadableRow,
			func(ctx context.Context) (int, error) {
				out, err := ob.Balances(ctx, "a", account)
				return len(out.Balances), err
			}},
		"openbanking.Transactions, booked": {`{"account":{},"transactions":{"booked":[`, `{"transactionId":"%"}`, `["` + value + `"]`, "]}}", openbanking.ErrUnreadableRow,
			func(ctx context.Context) (int, error) {
				out, err := ob.Transactions(ctx, "a", statement)
				return len(out.Transactions.Booked), err
			}},
		"openbanking.Transactions, pending": {`{"account":{},"transactions":{"pending":[`, `{"transactionId":"%"}`, `["` + value + `"]`, "]}}", openbanking.ErrUnreadableRow,
			func(ctx context.Context) (int, error) {
				out, err := ob.Transactions(ctx, "a", statement)
				return len(out.Transactions.Pending), err
			}},
		"openbanking.TransactionsAll": {`{"account":{},"transactions":{"booked":[`, `{"transactionId":"%"}`, `["` + value + `"]`, "]}}", openbanking.ErrUnreadableRow,
			func(ctx context.Context) (int, error) { return walkedRows(t, ob.TransactionsAll(ctx, "a", statement)) }},
		"installment.DailyReport": {`{"orders":[`, `{"order_id":"%","total_sum":1,"transferred_sum":1,"commission":1}`, `{"order_id":"` + value + `","total_sum":1}`, "]}", installment.ErrIncompleteResponse,
			func(ctx context.Context) (int, error) {
				out, err := parts.DailyReport(ctx, "2026-01-02")
				return len(out), err
			}},
		"installment.OrderData, returns": {`{"total_sum":1,"reverse_list":[`, `{"sum":1,"timestamp":"%"}`, `{"timestamp":"` + value + `"}`, "]}", installment.ErrIncompleteResponse,
			func(ctx context.Context) (int, error) {
				out, err := parts.OrderData(ctx, "o")
				return len(out.ReverseList), err
			}},
	} {
		t.Run(name, func(t *testing.T) {
			row := func(form, number string) string { return strings.ReplaceAll(form, "%", number) }
			answer := func(rows ...string) string { return tc.before + strings.Join(rows, ",") + tc.after }

			body = answer(row(tc.good, "1"), row(tc.good, "2"))
			got, err := tc.call(t.Context())
			require.NoError(t, err)
			require.Equal(t, 2, got)

			body = answer(row(tc.good, "1"), row(tc.bad, "2"), row(tc.good, "3"), "null", "7", row(tc.good, "4"))
			got, err = tc.call(t.Context())
			require.Error(t, err)
			assert.Equal(t, 3, got)
			assert.ElementsMatch(t, []int{1, 3, 4}, rowErrorsIn(err), "a row without a time comes first in a range")
			_, ok := errors.AsType[*monobank.RowError](err)
			assert.True(t, ok)
			assert.NotContains(t, err.Error(), value)
			assert.NotContains(t, err.Error(), "7,", "no value of a row")
			if tc.sentinel != nil {
				require.ErrorIs(t, err, tc.sentinel)
			}
			assert.False(t, monobank.MayHaveBeenDone(err), "a read")

			// A list with no readable row is not an empty one.
			body = answer(row(tc.bad, "1"))
			got, err = tc.call(t.Context())
			assert.Zero(t, got)
			assert.Equal(t, []int{0}, rowErrorsIn(err))
		})
	}
}
