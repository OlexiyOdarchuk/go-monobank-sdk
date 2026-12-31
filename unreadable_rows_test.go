package monobank_test

import (
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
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
		_, ok = errors.AsType[interface {
			error
			UnusableAnswer()
		}](err)
		assert.True(t, ok, "laravelmonobank answers 502 by this mark")
		all = append(all, err)
	}

	return rows, errors.Join(all...)
}

// In every list a row that cannot be read is an error with its number, and the
// other rows come.
func TestLists_unreadableRows(t *testing.T) {
	// GrantsIter paces its requests: 10 a minute.
	synctest.Test(t, checkUnreadableRows)
}

func checkUnreadableRows(t *testing.T) {
	t.Helper()
	// The clock starts in 2000.
	time.Sleep(time.Until(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)))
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
	} {
		func() { // no t.Run in a bubble
			t.Log(name)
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
			_, unusable := errors.AsType[interface {
				error
				UnusableAnswer()
			}](err)
			assert.True(t, unusable)
			assert.ElementsMatch(t, []int{1, 3, 4}, rowErrorsIn(err), "a row without a time comes first in a range")
			lost, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok)
			_, unusable = errors.AsType[interface {
				error
				UnusableAnswer()
			}](lost)
			assert.True(t, unusable, "one row by itself")
			assert.NotContains(t, err.Error(), value)
			assert.NotContains(t, err.Error(), "7,", "no value of a row")
			if tc.sentinel != nil {
				require.ErrorIs(t, err, tc.sentinel)
			}
			assert.False(t, monobank.MayHaveBeenDone(err), "a read")

			// A row with a field that came twice is such a row, and one with a
			// field that nobody knows is not.
			key, _, _ := strings.Cut(strings.TrimPrefix(tc.good, `{"`), `"`)
			twice := `{"` + strings.ToUpper(key) + `":null,` + strings.TrimPrefix(tc.good, "{")
			news := `{"zzNew":"` + value + `","zzNew":{"a":1,"a":2},` + strings.TrimPrefix(tc.good, "{")
			body = answer(row(tc.good, "1"), row(twice, "2"), row(news, "3"))
			got, err = tc.call(t.Context())
			assert.Equal(t, 2, got)
			assert.Equal(t, []int{1}, rowErrorsIn(err), "%v", err)
			require.ErrorContains(t, err, key)
			require.ErrorContains(t, err, "repeated")
			assert.NotContains(t, err.Error(), value)
			if tc.sentinel != nil {
				require.ErrorIs(t, err, tc.sentinel)
			}

			// An error code that is not read is one of these in a row, whether
			// or not there is a row that cannot be read.
			for _, field := range errorFields {
				coded := `{"` + field + `":null,"` + field + `":"",` + strings.TrimPrefix(tc.good, "{")
				body = answer(row(coded, "1"), row(tc.good, "2"))
				got, err = tc.call(t.Context())
				require.NoError(t, err, field)
				assert.Equal(t, 2, got, field)
				body = answer(row(coded, "1"), row(tc.bad, "2"), row(tc.good, "3"))
				got, err = tc.call(t.Context())
				assert.Equal(t, 2, got, field)
				assert.Equal(t, []int{1}, rowErrorsIn(err), field)
			}

			// A list with no readable row is not an empty one.
			body = answer(row(tc.bad, "1"))
			got, err = tc.call(t.Context())
			assert.Zero(t, got)
			assert.Equal(t, []int{0}, rowErrorsIn(err))
		}()
	}
}

// A row of a statement with an optional field of another type is read field by
// field, and an error code twice does not cost it there either.
func TestStatement_unreadCodeBesideAnOddField(t *testing.T) {
	bank := &replies{list: []reply{{http.StatusOK, `[{"id":"a","time":1700000100,"amount":1,"description":["x"],"errCode":"","errCode":null}]`, false}}}
	from := time.Unix(1700000000, 0)
	rows, err := personal.New("tok", monobank.WithHTTPDoer(bank)).Transactions(t.Context(), "0", from, from.Add(time.Hour))
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

// A list inside a single object: the object comes beside the error, but it is
// not whole, so the error is no RowError. By the refunds of an invoice a merchant
// decides whether to refund again.
func TestNestedLists_unreadableRows(t *testing.T) {
	var body string
	hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	opts := []monobank.Option{monobank.WithBaseURL("https://bank.example"), monobank.WithHTTPClient(hc)}
	parts, err := installment.New("store", "secret", installment.WithBaseURL("https://bank.example"), installment.WithHTTPClient(hc))
	require.NoError(t, err)
	acq, ob := acquiring.New("tok", opts...), openbanking.New(opts...)
	ctx := t.Context()
	invoice := func(refund string) string {
		return `{"invoiceId":"i","status":"success","amount":9,"ccy":980,"cancelList":[{"status":"success","amount":1,"ccy":980},` + refund + `]}`
	}
	refunds := func() (int, error) {
		out, err := acq.InvoiceStatus(ctx, "i")
		assert.Equal(t, "i", out.InvoiceID)

		return len(out.CancelList), err
	}
	for name, tc := range map[string]struct {
		body, text string
		sentinel   error
		call       func() (int, error)
	}{
		"refund without a status": {invoice(`{"extRef":"r1","amount":1}`), "cancelList[1] (extRef r1): the answer has no status", monobank.ErrEmptyResponse, refunds},
		"refund, amount":          {invoice(`{"status":"success","amount":"MARK"}`), "cancelList[1]: the answer has a amount that cannot be read", nil, refunds},
		"refund, null":            {invoice(`null`), "cancelList[1]: null, not an object", monobank.ErrEmptyResponse, refunds},
		"refund while polling": {invoice(`{"amount":1}`), "cancelList[1]: the answer has no status", monobank.ErrEmptyResponse, func() (int, error) {
			out, err := acq.PollInvoice(ctx, "i", acquiring.PollOptions{Interval: time.Second})

			return len(out.CancelList), err
		}},
		"return of an order": {`{"total_sum":1,"reverse_list":[{"sum":1},{"timestamp":"MARK"}]}`, "return 2: no sum", installment.ErrIncompleteResponse, func() (int, error) {
			out, err := parts.OrderData(ctx, "o")

			return len(out.ReverseList), err
		}},
		"balance of an account": {`{"accounts":[{"resourceId":"a","balances":[{"balanceAmount":{"currency":"UAH","amount":"1"}},{"balanceAmount":{"currency":"UAH","amount":"MARK"}}]}]}`,
			"accounts[0].balances[1] has no readable balanceAmount", openbanking.ErrUnreadableRow, func() (int, error) {
				out, err := ob.Accounts(ctx, openbanking.AccountsOptions{AccountOptions: openbanking.AccountOptions{ConsentID: "c"}, WithBalance: true})

				return len(out[0].Balances), err
			}},
		"balance, and an account": {`{"accounts":[{"resourceId":"a","balances":[{"balanceAmount":{"currency":"UAH","amount":"1"}},7]},7]}`,
			"accounts[0].balances[1] is not an object; before that: " + openbanking.ErrUnreadableRow.Error() + ": accounts[1] is not an object", openbanking.ErrUnreadableRow, func() (int, error) {
				out, err := ob.Accounts(ctx, openbanking.AccountsOptions{AccountOptions: openbanking.AccountOptions{ConsentID: "c"}, WithBalance: true})

				return len(out[0].Balances), err
			}},
	} {
		body = tc.body
		n, err := tc.call()
		assert.Equal(t, 1, n, name)
		require.ErrorContains(t, err, tc.text, name)
		assert.NotContains(t, err.Error(), "MARK", name)
		_, ok := errors.AsType[*monobank.RowError](err)
		assert.False(t, ok, name)
		if tc.sentinel != nil {
			require.ErrorIs(t, err, tc.sentinel, name)
		}
		_, unusable := errors.AsType[interface {
			error
			UnusableAnswer()
		}](err)
		assert.True(t, unusable, name)
	}
}
