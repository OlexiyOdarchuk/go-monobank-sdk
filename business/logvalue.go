package business

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// corp-api is the payroll surface of the SDK, which makes it the one
// carrying the densest personal data: employee names, ІНН, passport
// and ID-card numbers, IBANs, card numbers and per-person salary
// figures. The DTOs below therefore implement [slog.LogValuer] so a
// debug-level log of a request or response cannot turn into a payroll
// export.
//
// The masking rules match the bank and openbanking packages, so the
// same entity reads the same way wherever it surfaces in the SDK.
//
// Two traps are handled explicitly. slog does not reach through a
// slice to the element's LogValuer, so every slice of a redacting type
// has a named type of its own, logged as a group keyed by index (see
// listValue); and it does not reach through a struct field either, so
// every wrapper reduces its payload to counts and already-redacted
// groups rather than nesting raw values.

// listValue renders a list of n masked values as a group keyed by
// index ("0", "1", ...). slog has no list kind, and a []slog.Value
// passed as slog.AnyValue reaches the handler as an opaque value: the
// JSON handler encodes each element's unexported fields as {}, so the
// masked view would be lost. A group is a kind every handler encodes
// and ReplaceAttr can see into. Like any empty group, an empty list is
// left out of the record.
func listValue(n int, at func(i int) slog.Value) slog.Value {
	attrs := make([]slog.Attr, n)
	for i := range attrs {
		attrs[i] = slog.Attr{Key: strconv.Itoa(i), Value: at(i)}
	}

	return slog.GroupValue(attrs...)
}

// maskName keeps the first character and stars out the rest, leaving
// the length visible without naming the person.
func maskName(name string) string {
	if name == "" {
		return ""
	}
	r := []rune(name)
	if len(r) <= 1 {
		return "*"
	}
	return string(r[0]) + strings.Repeat("*", len(r)-1)
}

// redactIBAN keeps the country prefix and the last four digits.
func redactIBAN(iban string) string {
	if iban == "" {
		return ""
	}
	if len(iban) <= 6 {
		return "***"
	}
	return iban[:2] + "***" + iban[len(iban)-4:]
}

// redactID drops an ІНН / РНОКПП / ЄДРПОУ or a document number
// entirely. These are bare identifiers with no non-identifying prefix
// to anchor on, so keeping any digits would narrow the search space
// enough to re-identify the holder.
func redactID(id string) string {
	if id == "" {
		return ""
	}
	return "***"
}

// LogValue implements [slog.LogValuer], hiding the IBAN. The balance
// stays readable — it is the reason to log an account at all.
func (a Account) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("iban", redactIBAN(a.IBAN)),
		slog.Int("currency", a.Currency),
		slog.String("balance", a.BalanceMoney().String()),
	)
}

// Format prints, for every verb, the masked view that
// [Account.LogValue] gives slog.
func (a Account) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// Accounts is the result of [Client.Accounts].
type Accounts []Account

// LogValue implements [slog.LogValuer] for the slice.
func (as Accounts) LogValue() slog.Value {
	return listValue(len(as), func(i int) slog.Value { return as[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (as Accounts) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, as) }

// LogValue implements [slog.LogValuer]. A payroll contact is a named
// person with their tax number, identity document, account and card —
// only the opaque ids survive.
func (c Contact) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", c.ID),
		slog.Int64("leClientID", c.LEClientID),
		slog.String("fullName", maskName(c.FullName)),
		slog.String("inn", redactID(c.INN)),
		slog.String("documentType", string(c.DocumentType)),
		slog.String("documentNumber", redactID(c.DocumentNumber)),
		slog.String("documentSeries", redactID(c.DocumentSeries)),
		slog.String("iban", redactIBAN(c.IBAN)),
		slog.Bool("panSet", c.PAN != ""),
	)
}

// Format prints, for every verb, the masked view that
// [Contact.LogValue] gives slog.
func (c Contact) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// Contacts is a list of payroll contacts.
type Contacts []Contact

// LogValue implements [slog.LogValuer] for the slice.
func (cs Contacts) LogValue() slog.Value {
	return listValue(len(cs), func(i int) slog.Value { return cs[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (cs Contacts) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, cs) }

// LogValue implements [slog.LogValuer].
func (p ContactsPage) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("hasMore", p.HasMore),
		slog.Int("contacts", len(p.Contacts)),
	)
}

// Format prints, for every verb, the masked view that
// [ContactsPage.LogValue] gives slog.
func (p ContactsPage) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer]. This is a request body, but it
// is the same personal data as [Contact] on the way in.
func (r CreateContactRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("firstName", maskName(r.FirstName)),
		slog.String("lastName", maskName(r.LastName)),
		slog.String("middleName", maskName(r.MiddleName)),
		slog.String("inn", redactID(r.INN)),
		slog.String("documentType", string(r.DocumentType)),
		slog.String("documentNumber", redactID(r.DocumentNumber)),
		slog.String("documentSeries", redactID(r.DocumentSeries)),
		slog.String("iban", redactIBAN(r.IBAN)),
		slog.Bool("panSet", r.PAN != ""),
	)
}

// Format prints, for every verb, the masked view that
// [CreateContactRequest.LogValue] gives slog.
func (r CreateContactRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Amount stays readable: on its
// own, with the person masked, it is a figure rather than a salary
// attributable to anyone. AdditionalPurpose is free text that may name
// the person, so only its presence is logged.
func (r SalaryRecipient) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("fullName", maskName(r.FullName)),
		slog.String("inn", redactID(r.INN)),
		slog.String("documentType", string(r.DocumentType)),
		slog.String("documentNumber", redactID(r.DocumentNumber)),
		slog.String("documentSeries", redactID(r.DocumentSeries)),
		slog.String("iban", redactIBAN(r.IBAN)),
		slog.Int64("amount", r.Amount),
		slog.Bool("additionalPurposeSet", r.AdditionalPurpose != ""),
	)
}

// Format prints, for every verb, the masked view that
// [SalaryRecipient.LogValue] gives slog.
func (r SalaryRecipient) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// SalaryRecipients is the roster of a salary registry.
type SalaryRecipients []SalaryRecipient

// LogValue implements [slog.LogValuer] for the slice.
func (rs SalaryRecipients) LogValue() slog.Value {
	return listValue(len(rs), func(i int) slog.Value { return rs[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (rs SalaryRecipients) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, rs) }

// LogValue implements [slog.LogValuer]. A registry is a whole payroll
// run, so only its shape is logged.
func (r CreateSalaryRegistryRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("senderIban", redactIBAN(r.SenderIBAN)),
		slog.Int("recipients", len(r.Recipients)),
	)
}

// Format prints, for every verb, the masked view that
// [CreateSalaryRegistryRequest.LogValue] gives slog.
func (r CreateSalaryRegistryRequest) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue implements [slog.LogValuer]. Like a whole registry, a
// batch is logged by shape only.
func (r SubmitSalaryRegistryBatchRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("registryReference", r.RegistryReference),
		slog.String("senderIban", redactIBAN(r.SenderIBAN)),
		slog.Int("recipients", len(r.Recipients)),
	)
}

// Format prints, for every verb, the masked view that
// [SubmitSalaryRegistryBatchRequest.LogValue] gives slog.
func (r SubmitSalaryRegistryBatchRequest) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// LogValue implements [slog.LogValuer], hiding the counterparty and
// the free-text description.
func (s StatementItem) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", s.ID),
		slog.String("externalReference", s.ExternalReference),
		slog.Time("time", s.Time.Time),
		slog.String("amount", s.Amount.String()),
		slog.String("currencyCode", s.CurrencyCode),
		slog.String("status", string(s.Status)),
		slog.Bool("reverse", s.Reverse),
		slog.Bool("descriptionSet", s.Description != ""),
		slog.String("counterIban", redactIBAN(s.CounterIBAN)),
		slog.String("counterEdrpou", redactID(s.CounterEdrpou)),
		slog.String("counterName", maskName(s.CounterName)),
		slog.Bool("ultimateDebitSet", s.UltimateDebit != nil),
	)
}

// Format prints, for every verb, the masked view that
// [StatementItem.LogValue] gives slog.
func (s StatementItem) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// StatementItems is a page of statement entries.
type StatementItems []StatementItem

// LogValue implements [slog.LogValuer] for the slice.
func (ss StatementItems) LogValue() slog.Value {
	return listValue(len(ss), func(i int) slog.Value { return ss[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (ss StatementItems) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, ss) }

// LogValue implements [slog.LogValuer].
func (u UltimateDebit) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", redactID(u.ID)),
		slog.String("name", maskName(u.Name)),
	)
}

// Format prints, for every verb, the masked view that
// [UltimateDebit.LogValue] gives slog.
func (u UltimateDebit) Format(f fmt.State, verb rune) { redact.Format(f, verb, u.LogValue()) }

// LogValue implements [slog.LogValuer].
func (u StatementUltimateDebit) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("idCode", redactID(u.IDCode)),
		slog.String("name", maskName(u.Name)),
	)
}

// Format prints, for every verb, the masked view that
// [StatementUltimateDebit.LogValue] gives slog.
func (u StatementUltimateDebit) Format(f fmt.State, verb rune) { redact.Format(f, verb, u.LogValue()) }

// LogValue implements [slog.LogValuer].
func (r PaymentReceiver) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("iban", redactIBAN(r.IBAN)),
		slog.String("edrpou", redactID(r.EDRPOU)),
		slog.String("name", maskName(r.Name)),
	)
}

// Format prints, for every verb, the masked view that
// [PaymentReceiver.LogValue] gives slog.
func (r PaymentReceiver) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Destination is the payment
// purpose — free text that routinely names a person or a contract.
func (r PaymentRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("senderIban", redactIBAN(r.SenderIBAN)),
		slog.Attr{Key: "receiver", Value: r.Receiver.LogValue()},
		slog.Bool("destinationSet", r.Destination != ""),
		slog.Int64("amount", r.Amount),
		slog.String("currency", r.Currency),
		slog.String("externalReference", r.ExternalReference),
		slog.Bool("ultimateDebitSet", r.UltimateDebit != nil),
	)
}

// Format prints, for every verb, the masked view that
// [PaymentRequest.LogValue] gives slog.
func (r PaymentRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. A payslip attribute is a line
// of someone's pay slip — the name of the line is harmless, its value
// is not.
func (a BatchAttribute) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("attributeName", a.AttributeName),
		slog.Bool("valueSet", a.Value != ""),
		slog.Int("sortOrder", a.SortOrder),
	)
}

// Format prints, for every verb, the masked view that
// [BatchAttribute.LogValue] gives slog.
func (a BatchAttribute) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// BatchAttributes is the set of lines on one payslip.
type BatchAttributes []BatchAttribute

// LogValue implements [slog.LogValuer] for the slice.
func (as BatchAttributes) LogValue() slog.Value {
	return listValue(len(as), func(i int) slog.Value { return as[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (as BatchAttributes) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, as) }

// LogValue implements [slog.LogValuer]. Identification is the
// employee's tax number.
func (e BatchEmployee) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("identification", redactID(e.Identification)),
		slog.Int("attributes", len(e.Attributes)),
	)
}

// Format prints, for every verb, the masked view that
// [BatchEmployee.LogValue] gives slog.
func (e BatchEmployee) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// BatchEmployees is the roster of a payslip batch.
type BatchEmployees []BatchEmployee

// LogValue implements [slog.LogValuer] for the slice.
func (es BatchEmployees) LogValue() slog.Value {
	return listValue(len(es), func(i int) slog.Value { return es[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (es BatchEmployees) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, es) }

// LogValue implements [slog.LogValuer].
func (r BatchPayslipRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("period", r.Period),
		slog.Int("employees", len(r.Employees)),
	)
}

// Format prints, for every verb, the masked view that
// [BatchPayslipRequest.LogValue] gives slog.
func (r BatchPayslipRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Identifications is a list of
// tax numbers, so only its length is logged.
func (r DeletePayslipsRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("period", r.Period),
		slog.Int("identifications", len(r.Identifications)),
	)
}

// Format prints, for every verb, the masked view that
// [DeletePayslipsRequest.LogValue] gives slog.
func (r DeletePayslipsRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (e FailedEmployee) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("identification", redactID(e.Identification)),
		slog.String("reason", string(e.Reason)),
	)
}

// Format prints, for every verb, the masked view that
// [FailedEmployee.LogValue] gives slog.
func (e FailedEmployee) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// FailedEmployees lists the rows that did not make it into a batch.
type FailedEmployees []FailedEmployee

// LogValue implements [slog.LogValuer] for the slice.
func (es FailedEmployees) LogValue() slog.Value {
	return listValue(len(es), func(i int) slog.Value { return es[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (es FailedEmployees) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, es) }

// LogValue implements [slog.LogValuer]. The per-batch and overall
// counters are the useful part; the failed rows carry tax numbers, so
// only how many there are is logged.
func (r BatchPayslipResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("period", r.Period),
		slog.String("status", r.Status),
		slog.Int("employeesInBatch", r.BatchStats.EmployeesInBatch),
		slog.Int("successInBatch", r.BatchStats.SuccessInBatch),
		slog.Int("failedInBatch", r.BatchStats.FailedInBatch),
		slog.Int("failedEmployees", len(r.FailedEmployees)),
	)
}

// Format prints, for every verb, the masked view that
// [BatchPayslipResponse.LogValue] gives slog.
func (r BatchPayslipResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer], for the same reason as
// [BatchPayslipResponse.LogValue].
func (r ImportStatusResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("period", r.Period),
		slog.String("status", string(r.Status)),
		slog.Int("totalEmployees", r.TotalEmployees),
		slog.Int("totalSuccessEmployees", r.TotalSuccessEmployees),
		slog.Int("totalFailedEmployees", r.TotalFailedEmployees),
		slog.Int("failedEmployees", len(r.FailedEmployees)),
	)
}

// Format prints, for every verb, the masked view that
// [ImportStatusResponse.LogValue] gives slog.
func (r ImportStatusResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. DeclineReason is free text
// from the bank and can name an employee, so only whether it is set
// and its length are logged.
func (s SalaryRegistryStatus) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("status", string(s.Status)),
		slog.String("updatedAt", s.UpdatedAt),
		slog.Bool("declineReasonSet", s.DeclineReason != ""),
		slog.Int("declineReasonLen", len([]rune(s.DeclineReason))),
	)
}

// Format prints, for every verb, the masked view that
// [SalaryRegistryStatus.LogValue] gives slog.
func (s SalaryRegistryStatus) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }
