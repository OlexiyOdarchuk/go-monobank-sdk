package openbanking_test

import (
	"fmt"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

// A list prints its elements' masked views, also behind a pointer in a
// struct, a slice or a map.
func TestListsAreMasked(t *testing.T) {
	account := openbanking.AccountDetails{ResourceID: "r-1", IBAN: "UAMARK130000026007233566001"}
	tx := openbanking.Transaction{TransactionID: "tx-1", RemittanceInformationUnstructured: []string{"MARKpurpose"}}
	masktest.Run(t, []masktest.Case{
		{V: openbanking.AccountList{account}, Want: fmt.Sprintf("[%v]", account)},
		{V: openbanking.TransactionList{tx}, Want: fmt.Sprintf("[%v]", tx)},
		{V: openbanking.TransactionList{tx, tx}, Want: fmt.Sprintf("[%v %v]", tx, tx)},
	})
}
