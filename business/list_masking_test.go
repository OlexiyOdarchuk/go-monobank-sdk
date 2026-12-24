package business_test

import (
	"fmt"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
)

// A list prints its elements' masked views, also behind a pointer in a
// struct, a slice or a map.
func TestListsAreMasked(t *testing.T) {
	const iban = "UAMARK130000026007233566001"
	purpose := "MARKpurpose"
	account := business.Account{IBAN: iban, Currency: 980}
	contact := business.Contact{ID: "c-1", INN: "MARKinn", IBAN: iban}
	recipient := business.SalaryRecipient{INN: "MARKinn", IBAN: iban}
	item := business.StatementItem{ID: "op-1", Description: "MARKdescription", CounterIBAN: iban}
	attribute := business.BatchAttribute{AttributeName: "Нараховано", Value: "MARKvalue"}
	employee := business.BatchEmployee{Identification: "MARKid"}
	failed := business.FailedEmployee{Identification: "MARKid", Reason: business.ContactNotFound}
	found := business.SalaryRegistryRecipient{ID: "MARKrow", FullName: &purpose, Status: business.RecipientPaymentDone}
	problem := business.SalaryRegistryRecipientError{Description: "MARKproblem"}
	masktest.Run(t, []masktest.Case{
		{V: business.Accounts{account}, Want: fmt.Sprintf("[%v]", account)},
		{V: business.Contacts{contact}, Want: fmt.Sprintf("[%v]", contact)},
		{V: business.Contacts{contact, contact}, Want: fmt.Sprintf("[%v %v]", contact, contact)},
		{V: business.SalaryRecipients{recipient}, Want: fmt.Sprintf("[%v]", recipient)},
		{V: business.StatementItems{item}, Want: fmt.Sprintf("[%v]", item)},
		{V: business.BatchAttributes{attribute}, Want: fmt.Sprintf("[%v]", attribute)},
		{V: business.BatchEmployees{employee}, Want: fmt.Sprintf("[%v]", employee)},
		{V: business.FailedEmployees{failed}, Want: fmt.Sprintf("[%v]", failed)},
		{V: business.SalaryRegistryRecipients{found}, Want: fmt.Sprintf("[%v]", found)},
		{V: business.SalaryRegistryRecipientErrors{problem}, Want: "[***]"},
	})
}
