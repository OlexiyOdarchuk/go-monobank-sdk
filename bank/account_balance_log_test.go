package bank_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func TestAccount_BalanceInLogs(t *testing.T) {
	const iban = "UA213996220000026007233566001"
	decode := func(t *testing.T, amounts string) bank.Account {
		t.Helper()
		var a bank.Account
		body := `{"id":"acc-1","currencyCode":980,"iban":"` + iban + `"` + amounts + `}`
		require.NoError(t, json.Unmarshal([]byte(body), &a))
		return a
	}
	built := func(balance money.Money) bank.Account {
		return bank.Account{AccountID: "acc-1", Currency: currency.UAH, IBAN: iban, Balance: balance}
	}

	for _, tc := range []struct {
		name string
		acc  func(t *testing.T) bank.Account
		want string // the logged balance; "" means none is logged
	}{
		{"decoded without balance", func(t *testing.T) bank.Account { return decode(t, "") }, ""},
		{"decoded with creditLimit only", func(t *testing.T) bank.Account { return decode(t, `,"creditLimit":1000`) }, ""},
		{"decoded with null balance", func(t *testing.T) bank.Account { return decode(t, `,"balance":null`) }, ""},
		{"decoded with zero balance", func(t *testing.T) bank.Account { return decode(t, `,"balance":0`) }, "0.00 UAH"},
		{"decoded with balance", func(t *testing.T) bank.Account { return decode(t, `,"balance":12345`) }, "123.45 UAH"},
		{"built with balance", func(*testing.T) bank.Account { return built(money.New(12345, currency.UAH)) }, "123.45 UAH"},
		{"built with zero balance", func(*testing.T) bank.Account { return built(money.New(0, currency.UAH)) }, ""},
		{"decoded without balance, then set", func(t *testing.T) bank.Account {
			a := decode(t, "")
			a.Balance = money.New(12345, currency.UAH)
			return a
		}, "123.45 UAH"},
		{"decoded without balance, then marked", func(t *testing.T) bank.Account {
			a := decode(t, "")
			a.HasBalance = true
			return a
		}, "0.00 UAH"},
		{"reused for a response without balance", func(t *testing.T) bank.Account {
			a := decode(t, `,"balance":12345`)
			require.NoError(t, json.Unmarshal([]byte(`{"id":"acc-1","currencyCode":980}`), &a))
			return a
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acc := tc.acc(t)

			var buf bytes.Buffer
			slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", acc)
			var rec struct {
				V map[string]any `json:"v"`
			}
			require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), buf.String())
			require.Equal(t, "acc-1", rec.V["id"])
			assert.NotContains(t, buf.String(), iban)
			if tc.want == "" {
				assert.NotContains(t, rec.V, "balance")
			} else {
				assert.Equal(t, tc.want, rec.V["balance"])
			}

			buf.Reset()
			slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "v", acc)
			printed := fmt.Sprintf("%v", acc)
			assert.NotContains(t, buf.String(), iban)
			assert.NotContains(t, printed, iban)
			if tc.want == "" {
				assert.NotContains(t, buf.String(), "v.balance=")
				assert.NotContains(t, printed, "balance:")
			} else {
				assert.Contains(t, buf.String(), `v.balance="`+tc.want+`"`)
				assert.Contains(t, printed, "balance:"+tc.want)
			}
		})
	}
}

// Logging must not need state that JSON does not carry.
func TestAccount_DecodedWithoutBalanceEqualsLiteral(t *testing.T) {
	var got bank.Account
	require.NoError(t, json.Unmarshal([]byte(`{"id":"acc-1","currencyCode":980}`), &got))
	assert.Equal(t, bank.Account{
		AccountID:   "acc-1",
		Currency:    currency.UAH,
		Balance:     money.New(0, currency.UAH),
		CreditLimit: money.New(0, currency.UAH),
	}, got)
}
