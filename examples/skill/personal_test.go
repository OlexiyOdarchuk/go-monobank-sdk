package skill_test

import (
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func TestStatement(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("GET", "/personal/client-info", monobanktest.JSON(
		`{"clientId":"demo-client","accounts":[{"id":"demo","currencyCode":980,"balance":5000}]}`))
	s.Handle("GET", "/personal/statement/demo/1700000000/1700003600", monobanktest.JSON(
		`[{"id":"tx","time":1700000100,"amount":-4100,"operationAmount":-100,"currencyCode":840}]`))

	c := personal.New("fake", s.Option())
	defer c.Close()
	info, err := c.ClientInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Accounts) != 1 {
		t.Fatal("expected one account")
	}
	account := info.Accounts[0]
	from := time.Unix(1700000000, 0)
	rows, err := c.TransactionsRange(t.Context(), account.AccountID, from, from.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	rows.SetAccountCurrency(account.Currency)
	if len(rows) != 1 || rows[0].Amount.Code != currency.UAH || rows[0].OperationAmount.Code != currency.USD {
		t.Fatal("expected a USD purchase on a UAH account")
	}
}
