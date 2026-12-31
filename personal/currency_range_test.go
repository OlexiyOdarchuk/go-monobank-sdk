package personal

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// PaymentStatus leaves what it cannot read at zero, and a number outside 1 to
// 999 is no currency code. The state of the payment stays.
func TestPaymentStatus_currencyRange(t *testing.T) {
	for ccy, want := range map[string]currency.Code{
		"1": 1, "980": 980, "999": 999, "0": 0, "1000": 0, "-1": 0, "-980": 0, `"000"`: 0,
	} {
		var p PaymentStatus
		require.NoError(t, json.Unmarshal([]byte(`{"paymentId":"a","status":"success","amount":100,"ccy":`+ccy+`,"legs":[{"amount":5}]}`), &p), ccy)
		assert.Equal(t, want, p.Currency, ccy)
		assert.Equal(t, want, p.Amount.Code, ccy)
		assert.Equal(t, int64(100), p.Amount.Minor, ccy)
		assert.Equal(t, want, p.Legs[0].Amount.Code, ccy)
		assert.Equal(t, PaymentSuccess, p.Status, ccy)
	}
}

// An account keeps its other fields, as with any other value that cannot be
// read. A statement row is left out and the error names it.
func TestCurrencyRange_calls(t *testing.T) {
	for _, code := range []string{"-1", "1000"} {
		answer := func(body string) *Client {
			return newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		}
		info, err := answer(`{"clientId":"c","accounts":[{"id":"a","balance":5,"currencyCode":` + code + `}]}`).ClientInfo(t.Context())
		require.NoError(t, err, code)
		assert.Zero(t, info.Accounts[0].Currency, code)
		assert.Equal(t, money.New(5, 0), info.Accounts[0].Balance, code)

		from := time.Unix(1_700_000_000, 0)
		rows, err := answer(`[{"id":"a","time":1700000002,"amount":1,"currencyCode":`+code+`},{"id":"b","time":1700000001,"amount":1,"currencyCode":999}]`).
			Transactions(t.Context(), "0", from, from.Add(time.Hour))
		require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable, code)
		require.ErrorContains(t, err, "currencyCode of the row with time 1700000002", code)
		require.Len(t, rows, 1, code)
		assert.Equal(t, currency.Code(999), rows[0].Currency)
	}
}
