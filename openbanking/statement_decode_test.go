package openbanking

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The bookingStatus parameter of the published spec takes "booked", "pending"
// and "both", while its accountReport schema lists only "booked" and "_links".
// The name of the pending list is the value of the parameter. The formats of the
// dates are ISODate (2024-01-01) and RFC3339NanoDate (date-time).

// statementPage gets a page whose "transactions" value is report.
func statementPage(t *testing.T, status BookingStatus, report string) (*TransactionsResponse, error) {
	t.Helper()
	cli, last := newTestClient(t, jsonHandler(http.StatusOK,
		`{"account":{"iban":"UA41","currency":"UAH"},"transactions":`+report+`}`))
	page, err := cli.Transactions(t.Context(), "acc", TransactionsOptions{
		AccountOptions: AccountOptions{ConsentID: "c1"}, BookingStatus: status,
	})
	assert.Equal(t, []string{string(status)}, last().Query["bookingStatus"], "the filter is sent as asked")

	return page, err
}

func statementRow(id, date string) string {
	return fmt.Sprintf(`{"transactionId":%q,"bookingDate":%s,"transactionAmount":{"currency":"UAH","amount":"-1.5"},`+
		`"creditor":{"name":"ACME"},"remittanceInformationUnstructured":["purpose"]}`, id, date)
}

func rowIDs(rows TransactionList) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.TransactionID)
	}

	return ids
}

func TestTransactions_pendingRows(t *testing.T) {
	const day = `"2024-01-02"`
	next := `"_links":{"next":{"href":"https://ob/x?pageId=CURSOR"}}`

	t.Run("booked and pending", func(t *testing.T) {
		page, err := statementPage(t, BookingBoth, `{"booked":[`+statementRow("b1", day)+`,`+statementRow("b2", day)+
			`],"pending":[`+statementRow("p1", day)+`],`+next+`}`)
		require.NoError(t, err)
		require.Equal(t, []string{"b1", "b2"}, rowIDs(page.Transactions.Booked))
		require.Equal(t, []string{"p1"}, rowIDs(page.Transactions.Pending))
		assert.Equal(t, page.Transactions.Booked[0].TransactionAmount, page.Transactions.Pending[0].TransactionAmount)
		assert.Equal(t, "2024-01-02", page.Transactions.Pending[0].BookingDate.String())
		id, ok := NextPageID(page)
		assert.True(t, ok)
		assert.Equal(t, "CURSOR", id)
	})
	t.Run("only pending", func(t *testing.T) {
		page, err := statementPage(t, BookingPending, `{"pending":[`+statementRow("p1", day)+`]}`)
		require.NoError(t, err)
		assert.Empty(t, page.Transactions.Booked)
		assert.Equal(t, []string{"p1"}, rowIDs(page.Transactions.Pending))
	})
	t.Run("only booked", func(t *testing.T) {
		page, err := statementPage(t, BookingBooked, `{"booked":[`+statementRow("b1", day)+`]}`)
		require.NoError(t, err)
		assert.Equal(t, []string{"b1"}, rowIDs(page.Transactions.Booked))
		assert.Empty(t, page.Transactions.Pending)
	})
}

func TestAccountReport_pendingKeepsTheWireShape(t *testing.T) {
	out, err := json.Marshal(AccountReport{Pending: TransactionList{{TransactionID: "p1"}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"pending":[{"transactionId":"p1","transactionAmount":{"currency":"","amount":""}}]}`, string(out))

	out, err = json.Marshal(AccountReport{})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(out))
}

func TestAccountReport_logHasTheCountOfPendingRows(t *testing.T) {
	report := AccountReport{
		Booked:  TransactionList{{TransactionID: "b1"}},
		Pending: TransactionList{{TransactionID: "p1", Creditor: &Party{Name: "SECRETNAME"}}, {TransactionID: "p2"}},
	}
	for _, v := range []any{report, TransactionsResponse{Transactions: &report}} {
		out := fmt.Sprintf("%+v", v)
		assert.Contains(t, out, "booked:1")
		assert.Contains(t, out, "pending:2")
		assert.NotContains(t, out, "SECRETNAME")
	}
}

// badDates are values of a date field that name no day, null included.
var badDates = []string{
	`"02.01.2024"`, `"2024-02-30"`, `"2024-1-2"`, `"2024-01-02T10:00:00Z"`, `"soon"`, `""`, `null`,
	`20240102`, `true`, `{}`, `["2024-01-02"]`,
}

func TestTransactions_badDateKeepsThePage(t *testing.T) {
	for _, list := range []string{"booked", "pending"} {
		for _, bad := range badDates {
			t.Run(list+"/"+bad, func(t *testing.T) {
				page, err := statementPage(t, BookingBoth, `{"`+list+`":[`+
					statementRow("t1", `"2024-01-02"`)+`,`+statementRow("t2", bad)+`,`+statementRow("t3", `"2024-01-04"`)+`]}`)
				require.NoError(t, err)
				rows := page.Transactions.Booked
				if list == "pending" {
					rows = page.Transactions.Pending
				}
				require.Equal(t, []string{"t1", "t2", "t3"}, rowIDs(rows))
				assert.Equal(t, "2024-01-02", rows[0].BookingDate.String())
				assert.True(t, rows[1].BookingDate.IsZero())
				assert.Equal(t, "2024-01-04", rows[2].BookingDate.String())
				// The rest of the row is there.
				want := rows[0]
				want.TransactionID, want.BookingDate = "t2", Date{}
				assert.Equal(t, want, rows[1])
				assert.Equal(t, "ACME", rows[1].Creditor.Name)
				assert.Equal(t, []string{"purpose"}, rows[1].RemittanceInformationUnstructured)
			})
		}
	}
}

func TestTransactions_badCardTimeKeepsThePage(t *testing.T) {
	row := func(at string) string {
		return `{"transactionId":"t","bookingDate":"2024-01-02","transactionAmount":{"currency":"UAH","amount":"1"},` +
			`"cardTransaction":{"transactionDateTime":` + at + `,"tradeName":"ACME Store","merchantCategoryCode":"5411"}}`
	}
	// The second one is the example the spec gives for RFC3339NanoDate; it is
	// a Go layout, not a time.
	for _, bad := range []string{
		`"2024-01-02 15:04:05"`, `"2006-01-02T15:04:05.999999999Z07:00"`, `"2024-01-02"`, `"2024-13-02T15:04:05Z"`,
		`""`, `null`, `1704207845`, `false`, `{}`, `[]`,
	} {
		t.Run(bad, func(t *testing.T) {
			page, err := statementPage(t, BookingBooked,
				`{"booked":[`+row(bad)+`,`+row(`"2024-01-02T15:04:05.123456789+02:00"`)+`]}`)
			require.NoError(t, err)
			require.Len(t, page.Transactions.Booked, 2)
			odd, good := page.Transactions.Booked[0], page.Transactions.Booked[1]
			assert.Equal(t, "2024-01-02", odd.BookingDate.String())
			assert.Equal(t, &CardTransactionDetails{TradeName: "ACME Store", MerchantCategoryCode: "5411"}, odd.CardTransaction)
			want := time.Date(2024, 1, 2, 13, 4, 5, 123456789, time.UTC)
			assert.True(t, want.Equal(good.CardTransaction.TransactionDateTime))
		})
	}
}

// Only the dates are read this way: a field of another type elsewhere still
// refuses the page.
func TestTransactions_otherFieldsStayStrict(t *testing.T) {
	for _, row := range []string{
		`{"transactionId":5}`, `{"transactionAmount":"1"}`, `{"cardTransaction":{"tradeName":5}}`,
		`{"bookingDate":"bad","transactionId":5}`,
	} {
		_, err := statementPage(t, BookingBooked, `{"booked":[`+row+`]}`)
		assert.Error(t, err, row)
	}
}

// Decoding into a value that is already filled keeps, as encoding/json does,
// what the JSON does not name, and replaces what it does.
func TestTransaction_decodeIntoAFilledValue(t *testing.T) {
	filled := func() Transaction {
		return Transaction{
			TransactionID: "old", BookingDate: NewDate(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)),
			CardTransaction: &CardTransactionDetails{
				TradeName: "old", MerchantCategoryCode: "5411", TransactionDateTime: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
			},
		}
	}
	tx := filled()
	require.NoError(t, json.Unmarshal([]byte(`{"transactionId":"new","cardTransaction":{"tradeName":"new"}}`), &tx))
	want := filled()
	want.TransactionID, want.CardTransaction.TradeName = "new", "new"
	assert.Equal(t, want, tx)

	require.NoError(t, json.Unmarshal([]byte(`{"bookingDate":"bad","cardTransaction":{"transactionDateTime":"bad"}}`), &tx))
	assert.True(t, tx.BookingDate.IsZero(), "a bad date does not leave the previous one")
	assert.True(t, tx.CardTransaction.TransactionDateTime.IsZero())
	assert.Equal(t, "new", tx.TransactionID)
}

// The type itself refuses a malformed date, so Consent.ValidTo does too: an
// empty end of a consent would read as one that has none.
func TestConsent_badValidToIsStillAnError(t *testing.T) {
	for _, bad := range []string{`"31.12.2024"`, `"2024-02-30"`, `20241231`} {
		cli, _ := newTestClient(t, jsonHandler(http.StatusOK, `{"consentStatus":"valid","validTo":`+bad+`}`))
		_, err := cli.Consent(t.Context(), "c1")
		assert.ErrorContains(t, err, "decode response", bad)
	}
}
