package corporate

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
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

// The corporate client decodes every value of the spec's Account.type
// enum (v261113) into its bank.CardType constant.
func TestClientInfo_decodesCardTypes(t *testing.T) {
	types := []struct {
		wire string
		want bank.CardType
	}{
		{"black", bank.Black},
		{"white", bank.White},
		{"platinum", bank.Platinum},
		{"iron", bank.Iron},
		{"yellow", bank.Yellow},
		{"fop", bank.FOP},
		{"eAid", bank.EAid},
		{"rebuilding", bank.Rebuilding},
		{"atb", bank.ATB},
		{"madeInUkraine", bank.MadeInUkraine},
		{"diia", bank.Diia},
	}
	accounts := make([]string, 0, len(types))
	for i, tc := range types {
		accounts = append(accounts, `{"id":"a`+strconv.Itoa(i)+`","sendId":"","currencyCode":980,"maskedPan":[],"type":"`+tc.wire+`","iban":"UA1","balance":0,"creditLimit":0}`)
	}
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"permissions":"sSF","webHookUrl":"","accounts":[` + strings.Join(accounts, ",") + `]}`))
	})

	info, err := c.ClientInfo(context.Background(), "rq-1")
	require.NoError(t, err)
	require.Len(t, info.Accounts, len(types))
	for i, tc := range types {
		assert.Equal(t, tc.want, info.Accounts[i].Type, tc.wire)
		assert.Equal(t, tc.wire, string(info.Accounts[i].Type))
	}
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

// The spec (v261113) requires neither clientId nor accounts: with the
// monoID permission clientId comes only if the key may make payments.
func TestClientInfo_withoutClientID(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"permissions":"p","webHookUrl":"","name":"Test"}`))
	})
	info, err := c.ClientInfo(context.Background(), "rq-1")
	require.NoError(t, err)
	assert.Empty(t, info.ID)
	assert.Equal(t, "Test", info.Name)
}

// The spec: the answer is an array, and id, time and amount are required.
func TestTransactions_incompleteAnswer(t *testing.T) {
	from := time.Unix(1_700_000_000, 0)
	for body, want := range map[string]string{
		`null`:                     "null",
		`[{"time":1,"amount":1}]`:  "row 1: no id",
		`[{"id":"a","amount":1}]`:  "row 1: no time",
		`[{"id":"a","time":1}]`:    "row 1: no amount",
		`[{"id":"a","time":null}]`: "row 1: no time",
		`[{"id":null,"time":1}]`:   "row 1: no id",
	} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		txs, err := c.Transactions(context.Background(), "rq-1", "0", from, from.Add(time.Hour))
		require.ErrorContains(t, err, want, body)
		assert.Empty(t, txs)
		txs, err = c.TransactionsRange(context.Background(), "rq-1", "0", from, from.Add(time.Hour))
		require.ErrorContains(t, err, want, body)
		assert.Empty(t, txs)
	}
}
