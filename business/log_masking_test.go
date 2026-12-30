package business_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/vtopc/epoch"
)

const markedIBAN = "UAMARK130000026007233566001"

func TestMaskedView(t *testing.T) {
	at := epoch.Seconds{Time: time.Unix(1700000000, 0).UTC()}
	const atText = "2023-11-14 22:13:20 +0000 UTC"
	contact := business.Contact{
		ID: "c-1", LEClientID: 7391, FullName: "ПMARKname", INN: "MARKinn", DocumentType: business.IDCard,
		DocumentNumber: "MARKnumber", DocumentSeries: "MARKseries", IBAN: markedIBAN, PAN: "MARK1111",
	}
	recipient := business.SalaryRecipient{
		FullName: "ПMARKname", INN: "MARKinn", DocumentType: business.IDCard, DocumentNumber: "MARKnumber",
		DocumentSeries: "MARKseries", IBAN: markedIBAN, Amount: 7391, AdditionalPurpose: " MARKpurpose",
	}
	receiver := business.PaymentReceiver{IBAN: markedIBAN, EDRPOU: "MARKedrpou", Name: "ТMARKname"}
	const receiverView = "{iban:UA***6001 edrpou:*** name:Т***}"
	payment := business.WebhookPayment{
		ID: "op-1", ExternalReference: "ext-1", Time: at, Description: "MARKdescription", Amount: json.Number("42.5"),
		CurrencyCode: "980", ReceiptID: "MARKreceipt", SalaryRegistryID: "MARKregistry", CounterEdrpou: "MARKedrpou",
		CounterIBAN: markedIBAN, CompanyIBAN: markedIBAN, CounterName: "ПMARKname", Reverse: true,
		Status:        business.OperationDone,
		UltimateDebit: &business.StatementUltimateDebit{Name: "MARKdebit", IDCode: "MARKcode"},
	}
	const paymentView = "{id:op-1 externalReference:ext-1 time:" + atText + " amount:42.5 currencyCode:980 status:DONE " +
		"reverse:true descriptionSet:true receiptIdSet:true salaryRegistryIdSet:true companyIban:*** counterIban:*** " +
		"counterEdrpou:*** counterName:*** ultimateDebitSet:true}"
	masktest.Run(t, []masktest.Case{
		{V: contact, Want: "{id:c-1 leClientIDSet:true fullName:П*** inn:*** documentType:ID_CARD documentNumber:*** " +
			"documentSeries:*** iban:UA***6001 panSet:true}"},
		{V: business.ContactsPage{HasMore: false, Contacts: business.Contacts{contact}}, Want: "{hasMore:false contacts:1}"},
		{V: business.CreateContactRequest{
			FirstName: "ІMARKfirst", LastName: "ПMARKlast", MiddleName: "МMARKmiddle", INN: "MARKinn",
			DocumentType: business.IDCard, DocumentNumber: "MARKnumber", DocumentSeries: "MARKseries",
			IBAN: markedIBAN, PAN: "MARK1111",
		}, Want: "{firstName:І*** lastName:П*** middleName:М*** inn:*** documentType:ID_CARD documentNumber:*** " +
			"documentSeries:*** iban:UA***6001 panSet:true}"},
		{V: recipient, Want: "{fullName:П*** inn:*** documentType:ID_CARD documentNumber:*** documentSeries:*** " +
			"iban:UA***6001 amountSet:true additionalPurposeSet:true}"},
		{V: business.CreateSalaryRegistryRequest{
			RegistryName: "MARKregistry", SenderIBAN: markedIBAN, Recipients: business.SalaryRecipients{recipient},
		}, Want: "{senderIban:UA***6001 recipients:1}"},
		{V: business.SubmitSalaryRegistryBatchRequest{
			RegistryReference: "ref-1", RegistryName: "MARKregistry", SenderIBAN: markedIBAN,
			Recipients: business.SalaryRecipients{recipient},
		}, Want: "{registryReference:ref-1 senderIban:UA***6001 recipients:1}"},
		{V: business.SalaryRegistryStatus{
			Status: business.RegistryFailed, UpdatedAt: "2026-12-01T10:00:00Z", DeclineReason: "MARKreason",
		}, Want: "{status:FAILED updatedAt:2026-12-01T10:00:00Z declineReasonSet:true}"},
		{V: business.StatementItem{
			ID: "op-1", ExternalReference: "ext-1", Time: at, Description: "MARKdescription",
			Amount: money.New(4200, currency.UAH), CurrencyCode: "980", ReceiptID: "MARKreceipt",
			CounterEdrpou: "MARKedrpou", CounterIBAN: markedIBAN, CounterName: "ПMARKname", Reverse: true,
			Status:        business.OperationDone,
			UltimateDebit: &business.StatementUltimateDebit{Name: "MARKdebit", IDCode: "MARKcode"},
		}, Want: "{id:op-1 externalReference:ext-1 time:" + atText + " amount:42.00 UAH currencyCode:980 status:DONE " +
			"reverse:true descriptionSet:true counterIban:UA***6001 counterEdrpou:*** counterName:П*** ultimateDebitSet:true}"},
		{V: business.UltimateDebit{ID: "MARKid", Name: "ПMARKname"}, Want: "{id:*** name:П***}"},
		{V: business.StatementUltimateDebit{Name: "ПMARKname", IDCode: "MARKcode"}, Want: "{idCode:*** name:П***}"},
		{V: receiver, Want: receiverView},
		{V: business.PaymentRequest{
			SenderIBAN: markedIBAN, Receiver: receiver, Destination: "MARKdestination", Amount: 4200, Currency: "980",
			PayCode: "MARKpaycode", AdditionalInfo: "MARKinfo", ExternalReference: "ext-1",
			UltimateDebit: &business.UltimateDebit{ID: "MARKid", Name: "MARKname"},
		}, Want: "{senderIban:UA***6001 receiver:" + receiverView + " destinationSet:true amount:4200 currency:980 " +
			"externalReference:ext-1 ultimateDebitSet:true}"},
		{V: payment, Want: paymentView},
		{V: business.BatchAttribute{AttributeName: "Нараховано", Value: "MARKvalue", SortOrder: 2, AttributeSuffix: "MARK"},
			Want: "{attributeName:Нараховано valueSet:true sortOrder:2}"},
		{V: business.BatchEmployee{Identification: "MARKid", Attributes: business.BatchAttributes{{}, {}}},
			Want: "{identification:*** attributes:2}"},
		{V: business.FailedEmployee{Identification: "MARKid", Reason: business.ContactNotFound},
			Want: "{identification:*** reason:CONTACT_NOT_FOUND}"},
	})
	// WebhookEvent is not a wire type, but its fields are exported.
	masktest.Run(t, []masktest.Case{{
		V: business.WebhookEvent{
			EventID: "e-1", DeliveryID: "d-1", Type: business.WebhookPaymentIncoming, Timestamp: at.Time, Payment: payment,
		},
		Want: "{eventId:e-1 deliveryId:d-1 type:payment.incoming timestamp:" + atText + " payment:" + paymentView + "}",
	}})
}

// The number of a client and a salary have no mask of their own: only
// whether they are set is shown, and no form of the number.
func TestNumbersAreReducedToPresence(t *testing.T) {
	const number = 739182465
	for _, v := range []any{
		business.Contact{LEClientID: number},
		business.Contacts{{LEClientID: number}},
		business.SalaryRecipient{Amount: number},
		business.SalaryRecipients{{Amount: number}},
	} {
		out := printedAll(v) + logged(t, v)
		assert.NotContains(t, out, fmt.Sprint(number), "%T", v)
		assert.NotContains(t, out, fmt.Sprintf("%x", number), "%T", v)
	}
}

// A mask must not tell how long a name is, and an IBAN too short to hide
// anything is hidden as a whole.
func TestShortValues(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"", ""}, {"Я", "***"}, {"Ян", "Я***"}, {"Яна Довженко-Коваленко", "Я***"},
	} {
		assert.Contains(t, fmt.Sprint(business.PaymentReceiver{Name: c.name}), " name:"+c.want+"}", c.name)
	}
	for _, c := range []struct{ iban, want string }{
		{"", ""}, {"UA12345", "***"}, {"UA123456", "***"}, {"UA1234567", "UA***4567"},
		{"UA2132231300000260072335660€", "***"},
	} {
		assert.Contains(t, fmt.Sprint(business.PaymentReceiver{IBAN: c.iban}), "{iban:"+c.want+" edrpou:", c.iban)
	}
}

// Masking must not touch the wire format.
func TestJSONIsUnchanged(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{
			business.Contact{ID: "c", LEClientID: 7, FullName: "n", INN: "1", IBAN: "UA1", PAN: "4"},
			`{"id":"c","leClientID":7,"fullName":"n","inn":"1","iban":"UA1","pan":"4"}`,
		},
		{
			business.CreateContactRequest{FirstName: "f", LastName: "l", IBAN: "UA1"},
			`{"firstName":"f","lastName":"l","iban":"UA1"}`,
		},
		{
			business.SalaryRecipient{FullName: "n", INN: "1", IBAN: "UA1", Amount: 7},
			`{"fullName":"n","inn":"1","iban":"UA1","amount":7}`,
		},
		{
			business.SalaryRegistryStatus{Status: business.RegistryFailed, DeclineReason: "r"},
			`{"status":"FAILED","updatedAt":"","declineReason":"r"}`,
		},
		{business.PaymentReceiver{IBAN: "UA1", EDRPOU: "1", Name: "n"}, `{"iban":"UA1","edrpou":"1","name":"n"}`},
		{
			business.WebhookPayment{
				ID: "p", Time: epoch.Seconds{Time: time.Unix(1, 0)}, Amount: "1.5", CompanyIBAN: "UA1", CounterIBAN: "UA2",
				CounterEdrpou: "1", CounterName: "n",
			},
			`{"id":"p","time":1,"amount":1.5,"currencyCode":"","counterEdrpou":"1","counterIban":"UA2",` +
				`"companyIban":"UA1","counterName":"n","reverse":false,"status":""}`,
		},
	} {
		got, err := json.Marshal(c.v)
		assert.NoError(t, err)
		assert.Equal(t, c.want, string(got))
	}
}
