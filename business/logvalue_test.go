package business_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

// corp-api is the payroll surface, so these are the strings that must
// never appear in a log — whichever DTO carries them, and whether it
// is logged on its own, inside a slice, or inside a wrapper.
const (
	fullName = "Петренко Іван Миколайович"
	inn      = "3096889974"
	docNum   = "АБ123456"
	iban     = "UA213996220000026007233566001"
	pan      = "4441114455556666"
	edrpou   = "12345678"
	purpose  = "зарплата за вересень"
)

// docSeries is not a substring of any other value here, so its presence in
// a log line can only come from a series field.
const docSeries = "ЮЯ"

const receiptID = "rcpt-9f3a"

func ptrTo[T any](v T) *T { return &v }

// foundRecipient is a registry search hit with every personal field set.
func foundRecipient() business.SalaryRegistryRecipient {
	return business.SalaryRegistryRecipient{
		ID: "r-1", FullName: ptrTo(fullName), INN: ptrTo(inn), DocumentNumber: ptrTo(docNum),
		DocumentSeries: ptrTo(docSeries), IBAN: ptrTo(iban), Amount: ptrTo(int64(1234500)), Status: "DONE",
		ReceiptID: ptrTo(receiptID),
		Errors:    business.SalaryRegistryRecipientErrors{{Description: purpose + " " + fullName}},
	}
}

func logged(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "v", v)
	return buf.String()
}

func TestBusinessDTOs_LogValueRedacts(t *testing.T) {
	contact := business.Contact{
		ID: "c-1", FullName: fullName, INN: inn,
		DocumentNumber: docNum, DocumentSeries: "АБ", IBAN: iban, PAN: pan,
	}
	recipient := business.SalaryRecipient{
		FullName: fullName, INN: inn, DocumentNumber: docNum, IBAN: iban, Amount: 1234500,
		AdditionalPurpose: " " + purpose,
	}
	item := business.StatementItem{
		ID: "op-1", Description: purpose, CounterName: fullName,
		CounterEdrpou: edrpou, CounterIBAN: iban,
		UltimateDebit: &business.StatementUltimateDebit{Name: fullName, IDCode: inn},
	}
	employee := business.BatchEmployee{
		Identification: inn,
		Attributes:     business.BatchAttributes{{AttributeName: "Нараховано", Value: "12345.00"}},
	}
	all := []string{fullName, inn, docNum, iban, pan, edrpou, purpose}
	found := foundRecipient()
	searchSecrets := []string{fullName, inn, docNum, docSeries, iban, receiptID, "1234500", purpose}

	for _, tc := range []struct {
		name    string
		v       any
		secrets []string
	}{
		{"Contact", contact, all},
		{"Contacts slice", business.Contacts{contact}, all},
		{"ContactsPage", business.ContactsPage{Contacts: business.Contacts{contact}}, all},
		{"CreateContactRequest", business.CreateContactRequest{
			FirstName: "Іван", LastName: "Петренко", INN: inn,
			DocumentNumber: docNum, IBAN: iban, PAN: pan,
		}, []string{inn, docNum, iban, pan, "Петренко"}},
		{"SalaryRecipient", recipient, all},
		{"SalaryRecipients slice", business.SalaryRecipients{recipient}, all},
		{"CreateSalaryRegistryRequest", business.CreateSalaryRegistryRequest{
			SenderIBAN: iban, Recipients: business.SalaryRecipients{recipient},
		}, all},
		{"SubmitSalaryRegistryBatchRequest", business.SubmitSalaryRegistryBatchRequest{
			RegistryReference: "ref-1", SenderIBAN: iban,
			Recipients: business.SalaryRecipients{recipient},
		}, all},
		{"SearchSalaryRegistryRecipientRequest", business.SearchSalaryRegistryRecipientRequest{
			RegistryID: "reg-1", INN: inn, DocumentType: business.OldPassport,
			DocumentNumber: docNum, DocumentSeries: docSeries,
		}, []string{inn, docNum, docSeries}},
		{"SalaryRegistryRecipient", found, searchSecrets},
		{"SalaryRegistryRecipients slice", business.SalaryRegistryRecipients{found}, searchSecrets},
		{"SalaryRegistryRecipientErrors slice", found.Errors, []string{purpose, fullName}},
		{"SalaryRegistryRecipientSearchResponse", business.SalaryRegistryRecipientSearchResponse{
			RegistryState: "DONE", Recipients: business.SalaryRegistryRecipients{found},
		}, searchSecrets},
		{"Account", business.Account{IBAN: iban}, []string{iban}},
		{"Accounts slice", business.Accounts{{IBAN: iban}}, []string{iban}},
		{"StatementItem", item, all},
		{"StatementItems slice", business.StatementItems{item}, all},
		{"StatementUltimateDebit", business.StatementUltimateDebit{Name: fullName, IDCode: inn}, all},
		{"UltimateDebit", business.UltimateDebit{Name: fullName, ID: inn}, all},
		{"PaymentReceiver", business.PaymentReceiver{IBAN: iban, EDRPOU: edrpou, Name: fullName}, all},
		{"PaymentRequest", business.PaymentRequest{
			SenderIBAN: iban, Destination: purpose,
			Receiver: business.PaymentReceiver{IBAN: iban, EDRPOU: edrpou, Name: fullName},
		}, all},
		{"BatchAttribute", business.BatchAttribute{AttributeName: "Нараховано", Value: "12345.00"}, []string{"12345.00"}},
		{"BatchAttributes slice", business.BatchAttributes{{Value: "12345.00"}}, []string{"12345.00"}},
		{"BatchEmployee", employee, []string{inn, "12345.00"}},
		{"BatchEmployees slice", business.BatchEmployees{employee}, []string{inn, "12345.00"}},
		{"BatchPayslipRequest", business.BatchPayslipRequest{
			Period: "2026-01", Employees: business.BatchEmployees{employee},
		}, []string{inn, "12345.00"}},
		{"DeletePayslipsRequest", business.DeletePayslipsRequest{
			Period: "2026-01", Identifications: []string{inn},
		}, []string{inn}},
		{"FailedEmployee", business.FailedEmployee{Identification: inn}, []string{inn}},
		{"FailedEmployees slice", business.FailedEmployees{{Identification: inn}}, []string{inn}},
		{"BatchPayslipResponse", business.BatchPayslipResponse{
			FailedEmployees: business.FailedEmployees{{Identification: inn}},
		}, []string{inn}},
		{"ImportStatusResponse", business.ImportStatusResponse{
			FailedEmployees: business.FailedEmployees{{Identification: inn}},
		}, []string{inn}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := logged(t, tc.v)
			for _, secret := range tc.secrets {
				assert.NotContains(t, out, secret, "%s must not reach the log", secret)
			}
		})
	}
}

// Redaction is worthless if it hides what makes an entry actionable.
func TestBusinessDTOs_LogValueKeepsHandles(t *testing.T) {
	out := logged(t, business.Contact{ID: "c-1", IBAN: iban})
	assert.Contains(t, out, "c-1", "the opaque contact id is not PII")
	assert.Contains(t, out, "UA***6001", "an IBAN keeps its prefix and last four")

	out = logged(t, business.StatementItem{ID: "op-1", ExternalReference: "ext-7"})
	assert.Contains(t, out, "op-1")
	assert.Contains(t, out, "ext-7")
}

// The masked view of a list must survive every handler. A list used to
// be a []slog.Value, which the JSON handler wrote as [{}]: nothing
// leaked, but nothing useful was logged either.
func TestBusinessLists_LogValueUnderEveryHandler(t *testing.T) {
	const (
		maskedIBAN   = "UA***6001"
		redactedMark = "***"
	)
	for _, tc := range []struct {
		name string
		v    slog.LogValuer
		want string // a value the masked view keeps
		// secrets must not reach the log, besides the IBAN and the tax number.
		secrets []string
	}{
		{"Accounts", business.Accounts{{IBAN: iban, Currency: 980, Balance: 1}}, maskedIBAN, nil},
		{"Contacts", business.Contacts{{ID: "c-1", IBAN: iban}}, maskedIBAN, nil},
		{"SalaryRecipients", business.SalaryRecipients{{IBAN: iban, Amount: 1234500}}, maskedIBAN, nil},
		{"StatementItems", business.StatementItems{{ID: "op-7", CounterIBAN: iban}}, maskedIBAN, nil},
		{"BatchAttributes", business.BatchAttributes{{AttributeName: "Нараховано", Value: "12345.00"}}, "Нараховано", nil},
		{"BatchEmployees", business.BatchEmployees{{Identification: inn}, {Identification: inn}}, "***", nil},
		{"FailedEmployees", business.FailedEmployees{{Identification: inn, Reason: business.ContactNotFound}}, "CONTACT_NOT_FOUND", nil},
		{"SalaryRegistryRecipients", business.SalaryRegistryRecipients{foundRecipient()}, `DONE`,
			[]string{fullName, docNum, receiptID, "1234500", purpose}},
		{"SalaryRegistryRecipientErrors", foundRecipient().Errors, redactedMark, []string{purpose, fullName}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, newHandler := range map[string]func(*bytes.Buffer) slog.Handler{
				"json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
				"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
			} {
				var buf bytes.Buffer
				slog.New(newHandler(&buf)).Info("x", "v", tc.v)
				out := buf.String()
				assert.Contains(t, out, tc.want, "%s handler: %s", name, out)
				assert.NotContains(t, out, "{}", "%s handler: %s", name, out)
				assert.NotContains(t, out, iban, "%s handler", name)
				assert.NotContains(t, out, inn, "%s handler", name)
				for _, secret := range tc.secrets {
					assert.NotContains(t, out, secret, "%s handler: %s", name, out)
				}
			}
		})
	}
}

// Every element of a list is logged, in order, under its index.
func TestBusinessLists_JSONShape(t *testing.T) {
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v",
		business.Contacts{{ID: "c-1"}, {ID: "c-2"}})
	var rec struct {
		V map[string]struct {
			ID string `json:"id"`
		} `json:"v"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), buf.String())
	assert.Equal(t, "c-1", rec.V["0"].ID)
	assert.Equal(t, "c-2", rec.V["1"].ID)
}

// slog's JSON handler does not call LogValue on the elements of a bare
// slice: it encodes them, pointer fields included, so a response field
// logged on its own would print the payroll row in clear. Everything a
// caller can pull out of a recipient search is logged here through every
// handler and every fmt verb.
func TestSalaryRegistryRecipientSearch_FieldsLogMasked(t *testing.T) {
	const (
		receipt = receiptID
		amount  = "1234500"
	)
	body := `{"registryId":"reg-1","registryReference":null,"registryState":"DONE","recipients":[
		{"id":"r-1","fullName":"` + fullName + `","inn":"` + inn + `","documentType":"OLD_PASSPORT",
		"documentNumber":"` + docNum + `","documentSeries":"` + docSeries + `","iban":"` + iban + `","amount":` + amount + `,
		"status":"DONE","receiptId":"` + receipt + `","errors":[]},
		{"id":"r-2","fullName":null,"inn":null,"documentType":null,"documentNumber":null,"documentSeries":null,
		"iban":null,"amount":null,"status":"FAILED","receiptId":null,
		"errors":[{"description":"` + purpose + ` ` + fullName + `"}]}]}`
	var out business.SalaryRegistryRecipientSearchResponse
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	require.Len(t, out.Recipients, 2)
	require.Len(t, out.Recipients[1].Errors, 1)

	secrets := []string{fullName, inn, docNum, docSeries, iban, receipt, amount, purpose}
	for field, v := range map[string]any{
		"response":         out,
		"response pointer": &out,
		"Recipients":       out.Recipients,
		"recipient":        out.Recipients[0],
		"Errors":           out.Recipients[1].Errors,
		"error":            out.Recipients[1].Errors[0],
	} {
		t.Run(field, func(t *testing.T) {
			for name, newHandler := range map[string]func(*bytes.Buffer) slog.Handler{
				"json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
				"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
			} {
				var buf bytes.Buffer
				slog.New(newHandler(&buf)).Info("x", "v", v)
				for _, secret := range secrets {
					assert.NotContains(t, buf.String(), secret, "%s handler: %s", name, buf.String())
				}
			}
			printed := printedAll(v)
			for _, secret := range secrets {
				assert.NotContains(t, printed, secret)
			}
		})
	}

	// The masked view of the list is the useful part and must survive the JSON handler.
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", out.Recipients)
	assert.Contains(t, buf.String(), `"status":"DONE"`)
	assert.Contains(t, buf.String(), `"status":"FAILED"`)
}
