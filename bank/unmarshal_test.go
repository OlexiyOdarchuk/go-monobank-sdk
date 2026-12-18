package bank

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// Custom UnmarshalJSON на Account/Jar/Transaction має проставити Code у
// money.Money-поля з сусіднього CurrencyCode.

func TestAccount_UnmarshalJSON_propagatesCurrencyToMoney(t *testing.T) {
	in := []byte(`{
		"id":"acc-1",
		"balance":1234,
		"creditLimit":5000,
		"currencyCode":840,
		"type":"black",
		"iban":"UA1"
	}`)

	var a Account
	require.NoError(t, json.Unmarshal(in, &a))

	assert.Equal(t, int64(1234), a.Balance.Minor)
	assert.Equal(t, currency.USD, a.Balance.Code, "Balance.Code = currency.USD (840)")
	assert.Equal(t, int64(5000), a.CreditLimit.Minor)
	assert.Equal(t, currency.USD, a.CreditLimit.Code)
}

func TestAccount_UnmarshalJSON_preservesOtherFields(t *testing.T) {
	in := []byte(`{
		"id":"acc-1",
		"sendId":"snd-1",
		"balance":100,
		"creditLimit":0,
		"currencyCode":980,
		"cashbackType":"UAH",
		"maskedPan":["4141**1111","5555**2222"],
		"type":"white",
		"iban":"UA293220010000026"
	}`)

	var a Account
	require.NoError(t, json.Unmarshal(in, &a))

	assert.Equal(t, "acc-1", a.AccountID)
	assert.Equal(t, "snd-1", a.SendID)
	assert.Equal(t, CashbackUAH, a.CashbackType)
	assert.Equal(t, []string{"4141**1111", "5555**2222"}, a.CardMasks)
	assert.Equal(t, White, a.Type)
	assert.Equal(t, "UA293220010000026", a.IBAN)
}

func TestAccount_UnmarshalJSON_malformed(t *testing.T) {
	var a Account
	require.Error(t, json.Unmarshal([]byte(`{not json}`), &a))
}

func TestJar_UnmarshalJSON_propagatesCurrencyToMoney(t *testing.T) {
	in := []byte(`{
		"id":"jar-1",
		"title":"Донати",
		"description":"опис",
		"currencyCode":978,
		"balance":12345,
		"goal":100000
	}`)

	var j Jar
	require.NoError(t, json.Unmarshal(in, &j))

	assert.Equal(t, int64(12345), j.Balance.Minor)
	assert.Equal(t, currency.EUR, j.Balance.Code, "Balance.Code = currency.EUR (978)")
	assert.Equal(t, int64(100000), j.Goal.Minor)
	assert.Equal(t, currency.EUR, j.Goal.Code)
	assert.Equal(t, "Донати", j.Title)
}

func TestJar_UnmarshalJSON_malformed(t *testing.T) {
	var j Jar
	require.Error(t, json.Unmarshal([]byte(`{not json}`), &j))
}

func TestTransaction_UnmarshalJSON_propagatesCurrencyToAllMoneyFields(t *testing.T) {
	in := []byte(`{
		"id":"tx-1",
		"time":1700000000,
		"description":"оплата",
		"mcc":5411,
		"originalMcc":5411,
		"hold":false,
		"amount":-20000,
		"operationAmount":-20000,
		"currencyCode":980,
		"commissionRate":0,
		"cashbackAmount":100,
		"balance":50000
	}`)

	var tx Transaction
	require.NoError(t, json.Unmarshal(in, &tx))

	assert.Equal(t, currency.UAH, tx.Amount.Code)
	assert.Equal(t, currency.UAH, tx.OperationAmount.Code)
	assert.Equal(t, currency.UAH, tx.CommissionRate.Code)
	assert.Equal(t, currency.UAH, tx.CashbackAmount.Code)
	assert.Equal(t, currency.UAH, tx.Balance.Code)

	assert.Equal(t, int64(-20000), tx.Amount.Minor)
	assert.Equal(t, int64(100), tx.CashbackAmount.Minor)
	assert.Equal(t, int64(50000), tx.Balance.Minor)
}

func TestTransaction_UnmarshalJSON_preservesFOPFields(t *testing.T) {
	in := []byte(`{
		"id":"tx-fop",
		"amount":10000,
		"operationAmount":10000,
		"currencyCode":980,
		"balance":0,
		"receiptId":"R-001",
		"invoiceId":"INV-42",
		"counterEdrpou":"12345678",
		"counterIban":"UA9999"
	}`)

	var tx Transaction
	require.NoError(t, json.Unmarshal(in, &tx))

	assert.Equal(t, "R-001", tx.ReceiptID)
	assert.Equal(t, "INV-42", tx.InvoiceID)
	assert.Equal(t, "12345678", tx.EDRPOU)
	assert.Equal(t, "UA9999", tx.IBAN)
}

func TestTransaction_UnmarshalJSON_malformed(t *testing.T) {
	var tx Transaction
	require.Error(t, json.Unmarshal([]byte(`{not json}`), &tx))
}

// Перевірка, що ClientInfo роботає на повному payload (Account + Jar
// разом, з різними валютами).
func TestClientInfo_endToEnd(t *testing.T) {
	in := []byte(`{
		"clientId":"c1",
		"name":"Test",
		"accounts":[
			{"id":"a1","currencyCode":980,"balance":100,"creditLimit":0,"type":"black","iban":"UA1"},
			{"id":"a2","currencyCode":840,"balance":200,"creditLimit":0,"type":"white","iban":"UA2"}
		],
		"jars":[
			{"id":"j1","title":"j","currencyCode":978,"balance":300,"goal":1000}
		]
	}`)

	var info ClientInfo
	require.NoError(t, json.Unmarshal(in, &info))

	require.Len(t, info.Accounts, 2)
	assert.Equal(t, currency.UAH, info.Accounts[0].Balance.Code)
	assert.Equal(t, currency.USD, info.Accounts[1].Balance.Code)
	require.Len(t, info.Jars, 1)
	assert.Equal(t, currency.EUR, info.Jars[0].Balance.Code)
}

// managedClients reuses Account, so the per-account currency must be
// attached to the money fields exactly as it is for own accounts.
func TestClientInfo_UnmarshalJSON_managedClients(t *testing.T) {
	in := []byte(`{
		"clientId":"acct-1",
		"name":"Бухгалтер",
		"accounts":[],
		"jars":[],
		"managedClients":[
			{
				"clientId":"mc-1",
				"tin":"1234567890",
				"name":"Іван Петренко",
				"accounts":[
					{"id":"fop-uah","balance":10000,"creditLimit":0,"currencyCode":980,"type":"fop","iban":"UA111"},
					{"id":"fop-usd","balance":250,"creditLimit":100,"currencyCode":840,"type":"fop","iban":"UA222"}
				]
			}
		]
	}`)

	var info ClientInfo
	require.NoError(t, json.Unmarshal(in, &info))

	require.Len(t, info.ManagedClients, 1)
	mc := info.ManagedClients[0]
	assert.Equal(t, "mc-1", mc.ID)
	assert.Equal(t, "1234567890", mc.TIN)
	assert.Equal(t, "Іван Петренко", mc.Name)

	require.Len(t, mc.Accounts, 2)
	assert.Equal(t, int64(10000), mc.Accounts[0].Balance.Minor)
	assert.Equal(t, currency.UAH, mc.Accounts[0].Balance.Code)
	assert.Equal(t, currency.UAH, mc.Accounts[0].CreditLimit.Code)
	assert.Equal(t, currency.USD, mc.Accounts[1].Balance.Code)
	assert.Equal(t, int64(100), mc.Accounts[1].CreditLimit.Minor)
	assert.Equal(t, currency.USD, mc.Accounts[1].CreditLimit.Code)
	assert.Equal(t, FOP, mc.Accounts[1].Type)

	// Fields absent from the managedClients subset stay zero.
	assert.Empty(t, mc.Accounts[0].SendID)
	assert.Empty(t, mc.Accounts[0].CashbackType)
	assert.Empty(t, mc.Accounts[0].CardMasks)
}

// Absent managedClients is a valid payload (the field is optional).
func TestClientInfo_UnmarshalJSON_managedClientsAbsent(t *testing.T) {
	var info ClientInfo
	require.NoError(t, json.Unmarshal([]byte(`{"clientId":"c1","accounts":[],"jars":[]}`), &info))
	assert.Nil(t, info.ManagedClients)
}

// specCardTypes is the corporate spec's Account.type enum (v261113),
// in the spec's order. The personal spec's enum (v250818) is shorter:
// black, white, platinum, iron, fop, yellow, eAid.
var specCardTypes = []struct {
	wire string
	want CardType
}{
	{"black", Black},
	{"white", White},
	{"platinum", Platinum},
	{"iron", Iron},
	{"yellow", Yellow},
	{"fop", FOP},
	{"eAid", EAid},
	{"rebuilding", Rebuilding},
	{"atb", ATB},
	{"madeInUkraine", MadeInUkraine},
	{"diia", Diia},
}

// Every value of the spec's Account.type enum decodes into its
// constant, and the constant keeps the exact wire spelling.
func TestAccount_UnmarshalJSON_cardTypeSpecValues(t *testing.T) {
	for _, tc := range specCardTypes {
		t.Run(tc.wire, func(t *testing.T) {
			in := []byte(`{"id":"a1","currencyCode":980,"balance":0,"creditLimit":0,"type":"` + tc.wire + `","iban":"UA1"}`)

			var acc Account
			require.NoError(t, json.Unmarshal(in, &acc))
			assert.Equal(t, tc.want, acc.Type)
			assert.Equal(t, tc.wire, string(tc.want))
		})
	}
}

// The bank may add account types later: an unknown value must still
// decode, as the plain string it was sent as.
func TestAccount_UnmarshalJSON_cardTypeUnknownDecodes(t *testing.T) {
	var acc Account
	require.NoError(t, json.Unmarshal([]byte(`{"id":"a1","currencyCode":980,"type":"newProduct","iban":"UA1"}`), &acc))
	assert.Equal(t, CardType("newProduct"), acc.Type)
}
