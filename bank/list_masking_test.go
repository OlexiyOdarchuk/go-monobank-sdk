package bank_test

import (
	"fmt"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
)

// A list prints its elements' masked views, also behind a pointer in a
// struct, a slice or a map.
func TestListsAreMasked(t *testing.T) {
	const iban = "UAMARK130000026007233566001"
	account := bank.Account{Type: bank.Black, IBAN: iban, SendID: "MARKsend"}
	jar := bank.Jar{Title: "MARKtitle", SendID: "MARKsend"}
	client := bank.ManagedClient{ID: "MARKclient", TIN: "MARKtin"}
	tx := bank.Transaction{ID: "tx-1", IBAN: iban, Comment: "MARKcomment"}
	masktest.Run(t, []masktest.Case{
		{V: bank.Accounts{account}, Want: fmt.Sprintf("[%v]", account)},
		{V: bank.Accounts{account, account}, Want: fmt.Sprintf("[%v %v]", account, account)},
		{V: bank.Jars{jar}, Want: fmt.Sprintf("[%v]", jar)},
		{V: bank.ManagedClients{client}, Want: fmt.Sprintf("[%v]", client)},
		{V: bank.Transactions{tx}, Want: fmt.Sprintf("[%v]", tx)},
	})
}
