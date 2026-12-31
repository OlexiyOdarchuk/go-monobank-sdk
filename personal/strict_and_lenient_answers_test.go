package personal

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

func answering(t *testing.T, body string) *Client {
	t.Helper()

	return newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
}

func webhookWrites(t *testing.T) map[string]func(c *Client) error {
	t.Helper()

	return map[string]func(c *Client) error{
		"SetWebHook": func(c *Client) error { return c.SetWebHook(t.Context(), "https://example.com/hook") },
		"SetWebHookWithFilter": func(c *Client) error {
			return c.SetWebHookWithFilter(t.Context(), "https://example.com/hook", []byte(`{}`))
		},
		"DeleteWebHook": func(c *Client) error { return c.DeleteWebHook(t.Context()) },
	}
}

// The answer has nothing the caller needs, but a page of a proxy is not the
// bank's answer.
func TestWritesWithoutAResult(t *testing.T) {
	for name, call := range webhookWrites(t) {
		for _, body := range []string{``, " \n", `{}`, `{"status":"ok"}`, `[]`, `"ok"`, `true`, `1`, `null`} {
			assert.NoError(t, call(answering(t, body)), "%s %q", name, body)
		}
		for _, body := range []string{`<html>MARK</html>`, `ok`, `{"a"`} {
			err := call(answering(t, body))
			require.ErrorContains(t, err, "may have been done", "%s %q", name, body)
			assert.True(t, monobank.MayHaveBeenDone(err))
			assert.NotContains(t, err.Error(), "MARK")
		}
	}
}

func TestAnswersWithAnError(t *testing.T) {
	calls := webhookWrites(t)
	calls["ClientInfo"] = func(c *Client) error { _, err := c.ClientInfo(t.Context()); return err }
	calls["PaymentStatus"] = func(c *Client) error { _, err := c.PaymentStatus(t.Context(), "p"); return err }
	calls["CancelPayment"] = func(c *Client) error { _, err := c.CancelPayment(t.Context(), "p"); return err }
	const whole = `,"clientId":"c","paymentId":"p","status":"success"}`
	for name, call := range calls {
		for _, field := range []string{`"errorDescription":"no"`, `"errorCode":"NO"`, `"errCode":"NO"`} {
			err := call(answering(t, `{`+field+whole))
			var answer *monobank.APIError
			require.ErrorAs(t, err, &answer, "%s %s", name, field)
			assert.Equal(t, http.StatusOK, answer.StatusCode)
		}
		for _, field := range []string{`"errorDescription":" "`, `"errorDescription":null`, `"errCode":""`} {
			assert.NoError(t, call(answering(t, `{`+field+whole)), "%s %s", name, field)
		}
	}
}

func TestPaymentStatus_ofAnotherPayment(t *testing.T) {
	out, err := answering(t, `{"paymentId":"MARK","status":"success"}`).PaymentStatus(t.Context(), "p-1")
	require.ErrorContains(t, err, "another payment")
	assert.NotContains(t, err.Error(), "MARK")
	assert.NotContains(t, err.Error(), "p-1")
	assert.Nil(t, out)
}

// The time in the path is Unix time, and an account has no rows of 1970.
func TestTransactions_unsetFrom(t *testing.T) {
	c := newTestClient(t, nil)
	for _, to := range []time.Time{{}, time.Unix(1_700_000_000, 0)} {
		for _, from := range []time.Time{{}, time.Unix(-1, 0), time.Unix(0, 0), time.Unix(0, 999_999_999)} {
			check := func(err error) {
				require.ErrorIs(t, err, bank.ErrInvalidTimeRange)
				require.ErrorContains(t, err, "1970-01-01")
			}
			_, err := c.Transactions(t.Context(), "0", from, to)
			check(err)
			_, err = c.TransactionsRange(t.Context(), "0", from, to)
			check(err)
			for _, err := range c.TransactionsRangeIter(t.Context(), "0", from, to) {
				check(err)
			}
		}
	}
}

func TestClientInfo_optionalOfAnotherType(t *testing.T) {
	info, err := answering(t, `{"clientId":"c","name":5,"webHookUrl":{},"permissions":[],"isAdult":"yes",
		"accounts":[{"id":"a","type":7,"cashbackType":{},"maskedPan":["1*2",5],"currencyCode":"980","balance":10},{"id":"b","maskedPan":"x","currencyCode":{}}],
		"jars":[{"id":"j","title":5,"goal":"x","balance":true,"currencyCode":"USD"}],
		"managedClients":[{"clientId":"m","tin":true,"name":1,"accounts":[{"id":"ma","sendId":3}]}]}`).ClientInfo(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "c", info.ID)
	assert.Empty(t, info.Name+info.WebHookURL+info.Permissions)
	assert.Nil(t, info.IsAdult)
	require.Len(t, info.Accounts, 2)
	assert.Equal(t, []string{"1*2"}, info.Accounts[0].CardMasks)
	assert.Empty(t, info.Accounts[0].Type)
	assert.Equal(t, currency.UAH, info.Accounts[0].Balance.Code)
	assert.EqualValues(t, 10, info.Accounts[0].Balance.Minor)
	assert.Equal(t, bank.Account{AccountID: "b"}, info.Accounts[1])
	require.Len(t, info.Jars, 1)
	assert.Equal(t, currency.USD, info.Jars[0].Currency)
	assert.False(t, info.Jars[0].HasBalance)
	assert.Zero(t, info.Jars[0].Goal.Minor)
	require.Len(t, info.ManagedClients, 1)
	assert.Equal(t, "m", info.ManagedClients[0].ID)
	assert.Equal(t, bank.Accounts{{AccountID: "ma"}}, info.ManagedClients[0].Accounts)

	// What the call is for, and what would hide an account.
	for _, body := range []string{
		`{"clientId":5}`, `{"clientId":"c","accounts":5}`, `{"clientId":"c","accounts":["x"]}`, `{"clientId":"c","accounts":[{"id":[]}]}`,
		`{"clientId":"c","jars":"x"}`, `{"clientId":"c","jars":[{"id":1}]}`, `{"clientId":"c","managedClients":[{"clientId":1}]}`,
		`{"clientId":"c","managedClients":[{"clientId":"m","accounts":[{"id":1}]}]}`,
	} {
		_, err := answering(t, body).ClientInfo(t.Context())
		assert.Error(t, err, body)
	}
}

func TestTransactions_optionalOfAnotherType(t *testing.T) {
	from := time.Unix(1_700_000_000, 0)
	txs, err := answering(t, `[{"id":"a","time":1700000001,"amount":-5,"operationAmount":-5,"currencyCode":"UAH","mcc":"x","originalMcc":{},
		"hold":"no","description":5,"comment":[],"receiptId":1,"invoiceId":true,"counterEdrpou":{},"counterIban":7,"counterName":{}}]`).
		Transactions(t.Context(), "0", from, from.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, txs, 1)
	want := bank.Transaction{ID: "a", Time: txs[0].Time, Currency: currency.UAH}
	want.Amount.Minor, want.OperationAmount.Minor = -5, -5
	want.Amount.Code, want.OperationAmount.Code = currency.UAH, currency.UAH
	want.SetAccountCurrency(currency.UAH)
	want.CashbackAmount.Code = currency.UAH
	assert.Equal(t, want, txs[0])
}

// 0 would look like data, so an amount that cannot be read costs its row, and
// nothing but its row.
func TestTransactions_unreadableAmounts(t *testing.T) {
	from := time.Unix(1_700_000_000, 0)
	for _, field := range []string{"amount", "operationAmount", "balance", "commissionRate", "cashbackAmount", "currencyCode"} {
		row := map[string]string{"amount": "1"}
		row[field] = `"MARK"`
		bad := `{"id":"b","time":1700000002`
		for k, v := range row {
			bad += `,"` + k + `":` + v
		}
		c := answering(t, `[{"id":"a","time":1700000003,"amount":1},`+bad+`},{"id":"c","time":1700000001,"amount":3}]`)
		check := func(txs bank.Transactions, err error) {
			t.Helper()
			require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable, field)
			assert.ErrorContains(t, err, field)
			row, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok, field)
			assert.Equal(t, 1, row.Index, field)
			assert.NotContains(t, err.Error(), "1700000002")
			assert.NotContains(t, err.Error(), "MARK")
			ids := ""
			for i := range txs {
				ids += txs[i].ID
			}
			assert.Equal(t, "ac", ids, field)
		}
		check(c.Transactions(t.Context(), "0", from, from.Add(time.Hour)))
		check(c.TransactionsRange(t.Context(), "0", from, from.Add(time.Hour)))
		var txs bank.Transactions
		var lost error
		for tx, err := range c.TransactionsRangeIter(t.Context(), "0", from, from.Add(time.Hour)) {
			if err == nil {
				txs = append(txs, tx)

				continue
			}
			require.NoError(t, lost, "one error for the row")
			require.Len(t, txs, 1, "in the place of the row")
			lost = err
		}
		check(txs, lost)
	}
	// Without its id or time a row is lost too, and only it.
	for _, row := range []string{`{"id":5,"time":1700000002,"amount":1}`, `{"id":"b","time":"x","amount":1}`, `{"time":1700000002,"amount":"x"}`, `5`} {
		txs, err := answering(t, `[{"id":"a","time":1700000003,"amount":1},`+row+`]`).Transactions(t.Context(), "0", from, from.Add(time.Hour))
		require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable, row)
		assert.Len(t, txs, 1, row)
	}
}

// The bank keeps the newest 500 rows of a window; the walk goes on from the
// time of the oldest one, readable or not.
func TestTransactionsRange_walksPastUnreadableRows(t *testing.T) {
	const start, total = 1_700_000_000, 1300
	bad := map[int]bool{0: true, 7: true, 299: true, 300: true, 799: true, 800: true, 1299: true}
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		from, _ := strconv.Atoi(parts[len(parts)-2])
		to, _ := strconv.Atoi(parts[len(parts)-1])
		var rows []string
		// Two rows in each second.
		for i := total - 1; i >= 0 && len(rows) < bank.StatementMaxRows; i-- {
			at := start + i/2
			if at < from || at > to {
				continue
			}
			amount := "1"
			if bad[i] {
				amount = `"x"`
			}
			rows = append(rows, fmt.Sprintf(`{"id":"%d","time":%d,"amount":%s}`, i, at, amount))
		}
		_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
	})
	txs, err := c.TransactionsRange(t.Context(), "0", time.Unix(start, 0), time.Unix(start+total, 0))
	require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable)
	assert.ErrorContains(t, err, "; and 4 more")
	seen := map[string]int{}
	for i := range txs {
		seen[txs[i].ID]++
	}
	assert.Len(t, txs, total-len(bad))
	for i := range total {
		want := 1
		if bad[i] {
			want = 0
		}
		assert.Equal(t, want, seen[strconv.Itoa(i)], i)
	}
}
