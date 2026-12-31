package monobank_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

// wide is 30 000 000.01 UAH in kopecks, more than an int holds on a 32-bit
// system. The tests below matter there; CI runs them with GOARCH=386.
const wide int64 = 3_000_000_001

func TestWideAmounts_read(t *testing.T) {
	read := func(t *testing.T, text string, v any) {
		t.Helper()
		require.NoError(t, json.Unmarshal([]byte(text), v))
	}
	for name, amounts := range map[string]func(t *testing.T) []int64{
		"bank.Account": func(t *testing.T) []int64 {
			var v bank.Account
			read(t, `{"balance":3000000001,"creditLimit":3000000001,"currencyCode":980}`, &v)

			return []int64{v.Balance.Minor, v.CreditLimit.Minor}
		},
		"bank.Jar": func(t *testing.T) []int64 {
			var v bank.Jar
			read(t, `{"balance":3000000001,"goal":3000000001,"currencyCode":980}`, &v)

			return []int64{v.Balance.Minor, v.Goal.Minor}
		},
		"bank.Transaction": func(t *testing.T) []int64 {
			var v bank.Transaction
			read(t, `{"amount":3000000001,"operationAmount":3000000001,"commissionRate":3000000001,`+
				`"cashbackAmount":3000000001,"balance":3000000001,"currencyCode":980}`, &v)

			return []int64{v.Amount.Minor, v.OperationAmount.Minor, v.CommissionRate.Minor, v.CashbackAmount.Minor, v.Balance.Minor}
		},
		"jar.Info": func(t *testing.T) []int64 {
			var v jar.Info
			read(t, `{"amount":3000000001,"goal":3000000001,"currency":980}`, &v)

			return []int64{v.Money().Minor, v.GoalMoney().Minor}
		},
		"acquiring.InvoiceStatusResponse": func(t *testing.T) []int64 {
			var v acquiring.InvoiceStatusResponse
			read(t, `{"amount":3000000001,"finalAmount":3000000001,"ccy":980,"cancelList":[{"amount":3000000001}]}`, &v)
			require.Len(t, v.CancelList, 1)

			return []int64{v.Amount.Minor, v.FinalAmount.Minor, v.CancelList[0].Amount.Minor}
		},
		"business.StatementItem": func(t *testing.T) []int64 {
			var v business.StatementItem
			read(t, `{"amount":3000000001,"currencyCode":"980"}`, &v)

			return []int64{v.Amount.Minor}
		},
		"personal.PaymentStatus": func(t *testing.T) []int64 {
			var v personal.PaymentStatus
			read(t, `{"amount":3000000001,"ccy":980,"status":"success"}`, &v)

			return []int64{v.Amount.Minor}
		},
		"installment.Money": func(t *testing.T) []int64 {
			var v installment.Money
			read(t, `30000000.01`, &v)

			return []int64{v.Kopecks}
		},
		"relay.Filter": func(t *testing.T) []int64 {
			var v relay.Filter
			read(t, `{"minAmount":3000000001}`, &v)
			require.NotNil(t, v.MinAmount)

			return []int64{*v.MinAmount}
		},
	} {
		t.Run(name, func(t *testing.T) {
			for i, got := range amounts(t) {
				assert.Equal(t, wide, got, "amount %d", i)
			}
		})
	}
}

func TestWideAmounts_sent(t *testing.T) {
	for name, tc := range map[string]struct {
		value any
		want  string
	}{
		"acquiring.CreateInvoiceRequest": {acquiring.CreateInvoiceRequest{Amount: wide}, `"amount":3000000001`},
		"business.PaymentRequest":        {business.PaymentRequest{Amount: wide}, `"amount":3000000001`},
		"business.SalaryRecipient":       {business.SalaryRecipient{Amount: wide}, `"amount":3000000001`},
		"personal.PaymentCreateRequest":  {personal.PaymentCreateRequest{Amount: money.New(wide, currency.UAH)}, `"amount":3000000001`},
		"installment.Money":              {installment.NewMoney(30_000_000, 1), `30000000.01`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := json.Marshal(tc.value)
			require.NoError(t, err)
			assert.Contains(t, string(got), tc.want)
		})
	}
}

// The whole way: a request with the amount, and an answer with it.
func TestWideAmounts_overHTTP(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = io.WriteString(w, `{"invoiceId":"1","pageUrl":"https://pay.example/1","status":"success","amount":3000000001,"ccy":980}`)
	}))
	defer srv.Close()
	c := acquiring.New("token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))

	_, err := c.CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: wide})
	require.NoError(t, err)
	assert.Contains(t, body, `"amount":3000000001`)
	status, err := c.InvoiceStatus(t.Context(), "1")
	require.NoError(t, err)
	assert.Equal(t, wide, status.Amount.Minor)
}
