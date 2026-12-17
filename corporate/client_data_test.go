package corporate

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// With "S" or "F" alone the bank lists accounts without balance and
// creditLimit; that must not read as a real zero balance.
func TestClientInfo_balanceOnlyWhenSent(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/personal/client-info", r.URL.Path)
		_, _ = w.Write([]byte(`{"permissions":"sSF","webHookUrl":"","accounts":[
			{"id":"a1","sendId":"","currencyCode":980,"maskedPan":[],"type":"black","iban":"UA1","balance":12345,"creditLimit":0},
			{"id":"a2","sendId":"","currencyCode":980,"maskedPan":[],"type":"fop","iban":"UA2"},
			{"id":"a3","sendId":"","currencyCode":840,"maskedPan":[],"type":"white","iban":"UA3","balance":0}
		]}`))
	})

	info, err := c.ClientInfo(context.Background(), "rq-1")
	require.NoError(t, err)
	require.Len(t, info.Accounts, 3)

	withBalance := info.Accounts[0]
	assert.True(t, withBalance.HasBalance)
	assert.Equal(t, int64(12345), withBalance.Balance.Minor)
	assert.Equal(t, currency.UAH, withBalance.Balance.Code)
	assert.True(t, withBalance.HasCreditLimit, "a zero creditLimit that was sent is data")

	ibanOnly := info.Accounts[1]
	assert.False(t, ibanOnly.HasBalance)
	assert.False(t, ibanOnly.HasCreditLimit)
	assert.Equal(t, currency.UAH, ibanOnly.Balance.Code)

	zero := info.Accounts[2]
	assert.True(t, zero.HasBalance, "a zero balance that was sent is data")
	assert.Equal(t, int64(0), zero.Balance.Minor)
	assert.False(t, zero.HasCreditLimit)
}

// isAdult comes only with the permission "A"; absent is not "minor".
func TestClientInfo_isAdult(t *testing.T) {
	cases := []struct {
		name string
		body string
		want *bool
	}{
		{"adult", `{"permissions":"A","webHookUrl":"","isAdult":true}`, new(true)},
		{"not adult or unknown", `{"permissions":"A","webHookUrl":"","isAdult":false}`, new(false)},
		{"without A", `{"permissions":"s","webHookUrl":""}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})

			info, err := c.ClientInfo(context.Background(), "rq-1")
			require.NoError(t, err)
			assert.Equal(t, tc.want, info.IsAdult)
		})
	}
}
