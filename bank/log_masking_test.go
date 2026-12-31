package bank_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/vtopc/epoch"
)

const maskedIBANInput = "UAMARK130000026007233566001"

func TestMaskedView(t *testing.T) {
	adult := true
	account := bank.Account{
		AccountID: "MARKaccount", SendID: "MARKsend", Type: bank.Black, Currency: currency.UAH, IBAN: maskedIBANInput,
		CardMasks: []string{"MARK41XXXXXX4141", "MARK5"}, Balance: money.New(12345, currency.UAH),
		CreditLimit: money.New(777, currency.UAH), HasBalance: true,
	}
	jar := bank.Jar{
		ID: "MARKjar", SendID: "MARKsend", Title: "MARKtitle", Description: "MARKdescription", Currency: currency.UAH,
		Balance: money.New(100, currency.UAH), Goal: money.New(200, currency.UAH),
	}
	managed := bank.ManagedClient{
		ID: "MARKclient", TIN: "MARKtin", Name: "ОMARKname", Accounts: bank.Accounts{account},
	}
	masktest.Run(t, []masktest.Case{
		{V: account, Want: "{id:*** type:black currency:UAH iban:UA***6001 cardMasks:[****4141 ****] balance:123.45 UAH}"},
		{V: jar, Want: "{id:*** currency:UAH balance:1.00 UAH goal:2.00 UAH titleSet:true descriptionSet:true}"},
		{V: managed, Want: "{clientId:*** name:О*** tin:*** accounts:1}"},
		{V: bank.ClientInfo{
			ID: "MARKclient", Name: "ОMARKname", WebHookURL: "https://MARK:MARK@hook.example/MARK?a=MARK#MARK",
			Permissions: "MARK", Accounts: bank.Accounts{account}, Jars: bank.Jars{jar, jar},
			ManagedClients: bank.ManagedClients{managed}, IsAdult: &adult,
		}, Want: "{clientId:*** name:О*** webHookUrl:https://hook.example/*** accounts:1 jars:2 managedClients:1}"},
		{V: bank.Transaction{
			ID: "tx-1", Time: epoch.Seconds{Time: time.Unix(1700000000, 0).UTC()}, Description: "MARKdescription",
			MCC: 4829, Hold: true, Amount: money.New(-4200, currency.UAH), Currency: currency.UAH, Comment: "MARKcomment",
			ReceiptID: "MARKreceipt", InvoiceID: "MARKinvoice", EDRPOU: "MARKedrpou", IBAN: maskedIBANInput,
			CounterName: "ОMARKcounter",
		}, Want: "{id:tx-1 time:2023-11-14 22:13:20 +0000 UTC amount:-42.00 UAH currency:UAH mcc:4829 hold:true " +
			"descriptionSet:true commentSet:true counterIban:UA***6001 counterEdrpou:*** counterName:***}"},
	})
}

// A mask must not tell how long a name is.
func TestNameMaskHidesLength(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"", ""}, {"Я", "***"}, {"Ян", "Я***"}, {"Яна Довженко-Коваленко", "Я***"},
	} {
		assert.Contains(t, fmt.Sprint(bank.ClientInfo{Name: c.name}), " name:"+c.want+" webHookUrl:", c.name)
		assert.Contains(t, fmt.Sprint(bank.ManagedClient{Name: c.name}), " name:"+c.want+" tin:", c.name)
	}
}

// A value too short to hide anything, or one that could be cut inside a
// character, is hidden as a whole.
func TestAccountShortValues(t *testing.T) {
	for _, c := range []struct{ iban, want string }{
		{"", ""}, {"UA12345", "***"}, {"UA123456", "***"}, {"UA1234567", "UA***4567"},
		{"UA2132231300000260072335660€", "***"},
	} {
		assert.Contains(t, fmt.Sprint(bank.Account{IBAN: c.iban}), " iban:"+c.want+" cardMasks:", c.iban)
		assert.Contains(t, fmt.Sprint(bank.Transaction{IBAN: c.iban}), " counterIban:"+c.want+" counterEdrpou:", c.iban)
	}
	for _, c := range []struct{ card, want string }{
		{"", ""}, {"1234", "****"}, {"12345", "****"}, {"123456", "****"}, {"1234567", "****4567"},
		{"537541**41€", "****"}, {"537541******1234", "****1234"},
	} {
		assert.Contains(t, fmt.Sprint(bank.Account{CardMasks: []string{c.card}}), " cardMasks:["+c.want+"]", c.card)
	}
}

// Masking must not touch the wire format.
func TestJSONIsUnchanged(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{
			bank.Account{
				AccountID: "a", SendID: "s", IBAN: "UA1", CardMasks: []string{"5375"}, Type: bank.Black, Currency: currency.UAH,
			},
			`{"id":"a","sendId":"s","balance":0,"creditLimit":0,"currencyCode":980,"cashbackType":"",` +
				`"maskedPan":["5375"],"type":"black","iban":"UA1"}`,
		},
		{
			bank.Jar{ID: "j", SendID: "s", Title: "t", Description: "d", Currency: currency.UAH},
			`{"id":"j","sendId":"s","title":"t","description":"d","currencyCode":980,"balance":0,"goal":0}`,
		},
		{
			bank.Transaction{
				ID: "x", Time: epoch.Seconds{Time: time.Unix(1, 0)}, CounterName: "n", IBAN: "UA1", Comment: "c", EDRPOU: "1",
				ReceiptID: "r", InvoiceID: "i", Description: "d",
			},
			`{"id":"x","time":1,"description":"d","mcc":0,"originalMcc":0,"hold":false,"amount":0,"operationAmount":0,` +
				`"currencyCode":0,"commissionRate":0,"cashbackAmount":0,"balance":0,"comment":"c","receiptId":"r",` +
				`"invoiceId":"i","counterEdrpou":"1","counterIban":"UA1","counterName":"n"}`,
		},
		{bank.ManagedClient{ID: "m", TIN: "1", Name: "n"}, `{"clientId":"m","tin":"1","name":"n","accounts":null}`},
		{
			bank.ClientInfo{ID: "c", Name: "n", WebHookURL: "https://h.example/p"},
			`{"clientId":"c","name":"n","webHookUrl":"https://h.example/p","accounts":null,"jars":null}`,
		},
	} {
		got, err := json.Marshal(c.v)
		assert.NoError(t, err)
		assert.Equal(t, c.want, string(got))
	}
}
