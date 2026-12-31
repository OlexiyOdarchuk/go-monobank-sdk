package openbanking

import (
	"fmt"
	"log/slog"
	"strconv"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Open Banking payloads are made almost entirely of other people's
// data: IBANs, names, taxpayer ids, payment purposes. The DTOs below
// therefore implement [slog.LogValuer] so that a debug-level
// slog.Any() of a response cannot dump a customer's statement into a
// log aggregator.
//
// The masking rules deliberately match the bank package (an IBAN
// keeps its country prefix and last four, a name keeps its initial),
// so the same entity reads the same way wherever it surfaces in the
// SDK.
//
// Note the collection types further down: slog does not reach through
// a plain slice to the element's LogValuer, so a []Transaction would
// print in full despite Transaction having a LogValue. Every slice of
// a redacting type therefore has a named type of its own, logged as a
// group keyed by index (see listValue).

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

// maskName keeps the first character and hides the rest, the length
// included.
func maskName(name string) string { return redact.Name(name) }

// redactIBAN keeps the country prefix and the last four digits —
// enough to tell two accounts apart in a log, not enough to pay into
// one.
func redactIBAN(iban string) string {
	return redact.IBAN(iban)
}

// redactID drops a taxpayer id (РНОКПП) or company code (ЄДРПОУ)
// entirely. Unlike an IBAN these are bare identifiers with no
// non-identifying prefix to anchor on, so keeping any digits would
// narrow the search space enough to re-identify the holder.
func redactID(id string) string {
	if id == "" {
		return ""
	}
	return "***"
}

// maskConsentID keeps the last four characters of a consent id, and nothing of
// one with eight characters or fewer, as monobank-rs does. An empty id stays
// empty, so a missing one is still visible.
func maskConsentID(id string) string {
	const shown, hiddenAtLeast = 4, 5
	r := []rune(id)
	if len(r) < shown+hiddenAtLeast {
		return redact.Secret(id)
	}

	return redact.Mask + string(r[len(r)-shown:])
}

// LogValue implements [slog.LogValuer]. The identifiers name the
// customer, and IPAddress is their device address, so only their
// presence and type survive.
func (p PSU) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", redactID(p.ID)),
		slog.String("idType", string(p.IDType)),
		slog.String("corporateId", redactID(p.CorporateID)),
		slog.String("corporateIdType", string(p.CorporateIDType)),
		slog.Bool("ipAddressSet", p.IPAddress != ""),
	)
}

// Format prints, for every verb, the masked view that
// [PSU.LogValue] gives slog.
func (p PSU) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer], hiding the IBAN.
func (a AccountReference) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("iban", redactIBAN(a.IBAN)),
		slog.String("currency", a.Currency),
		slog.String("product", a.Product),
	)
}

// Format prints, for every verb, the masked view that
// [AccountReference.LogValue] gives slog.
func (a AccountReference) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// LogValue implements [slog.LogValuer], hiding the IBAN.
func (a PaymentAccountReference) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("iban", redactIBAN(a.IBAN)),
		slog.String("currency", a.Currency),
	)
}

// Format prints, for every verb, the masked view that
// [PaymentAccountReference.LogValue] gives slog.
func (a PaymentAccountReference) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// LogValue implements [slog.LogValuer], hiding the IBAN. ResourceID
// is an opaque bank-side handle, so it stays readable — it is what
// makes a log entry actionable.
func (a AccountDetails) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("resourceId", a.ResourceID),
		slog.String("iban", redactIBAN(a.IBAN)),
		slog.String("currency", a.Currency),
		slog.String("product", a.Product),
		slog.Int("balances", len(a.Balances)),
	)
}

// Format prints, for every verb, the masked view that
// [AccountDetails.LogValue] gives slog.
func (a AccountDetails) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// LogValue implements [slog.LogValuer], masking the counterparty.
func (p Party) LogValue() slog.Value {
	return slog.GroupValue(slog.String("name", maskName(p.Name)))
}

// Format prints, for every verb, the masked view that
// [Party.LogValue] gives slog.
func (p Party) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer]. Both the beneficiary's name
// and their taxpayer/company id identify a real party.
func (c Creditor) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("name", maskName(c.Name)),
		slog.String("creditorId", redactID(c.CreditorID)),
		slog.String("creditorIdType", string(c.CreditorIDType)),
	)
}

// Format prints, for every verb, the masked view that
// [Creditor.LogValue] gives slog.
func (c Creditor) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer]. The counterparties go through
// their own redaction and the payment purpose is reduced to its
// presence — free text is where card numbers and phone numbers end up
// in practice.
func (t Transaction) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("transactionId", t.TransactionID),
		slog.String("amount", t.TransactionAmount.Value),
		slog.String("currency", t.TransactionAmount.Currency),
		slog.Bool("remittanceInfoSet", len(t.RemittanceInformationUnstructured) > 0),
	}
	if !t.BookingDate.IsZero() {
		attrs = append(attrs, slog.String("bookingDate", t.BookingDate.String()))
	}
	// Resolved eagerly rather than via slog.Any: inside
	// [TransactionList.LogValue] the group is carried as a plain
	// value, and an unresolved LogValuer there would print in full.
	if t.Creditor != nil {
		attrs = append(attrs, slog.Attr{Key: "creditor", Value: t.Creditor.LogValue()})
	}
	if t.Debtor != nil {
		attrs = append(attrs, slog.Attr{Key: "debtor", Value: t.Debtor.LogValue()})
	}
	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [Transaction.LogValue] gives slog.
func (t Transaction) Format(f fmt.State, verb rune) { redact.Format(f, verb, t.LogValue()) }

// AccountList is the result of [Client.Accounts].
type AccountList []AccountDetails

// ByResourceID returns the account with the given resourceId.
// ok=false when none matches. The pointer aliases the slice element.
func (as AccountList) ByResourceID(id string) (*AccountDetails, bool) {
	for i := range as {
		if as[i].ResourceID == id {
			return &as[i], true
		}
	}
	return nil, false
}

// LogValue implements [slog.LogValuer] for the slice — see the note
// at the top of this file on why the element's LogValue is not
// enough.
func (as AccountList) LogValue() slog.Value {
	return listValue(len(as), func(i int) slog.Value { return as[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (as AccountList) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, as) }

// TransactionList is a page of statement entries.
type TransactionList []Transaction

// LogValue implements [slog.LogValuer] for the slice, for the same
// reason as [AccountList.LogValue].
func (ts TransactionList) LogValue() slog.Value {
	return listValue(len(ts), func(i int) slog.Value { return ts[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (ts TransactionList) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, ts) }

// A struct is as leaky as a slice: slog renders a field holding a
// redacting type with %v unless the enclosing struct redacts too. The
// wrappers below therefore reduce their payload to counts and already
// redacted groups, the way bank.ClientInfo does.

// LogValue implements [slog.LogValuer].
func (a Account) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("iban", redactIBAN(a.IBAN)),
		slog.String("currency", a.Currency),
	)
}

// Format prints, for every verb, the masked view that
// [Account.LogValue] gives slog.
func (a Account) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// LogValue implements [slog.LogValuer].
func (a AccountAccessRights) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "account", Value: a.Account.LogValue()},
		slog.Any("rights", a.Rights),
	)
}

// Format prints, for every verb, the masked view that
// [AccountAccessRights.LogValue] gives slog.
func (a AccountAccessRights) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// LogValue implements [slog.LogValuer]. Only how many accounts were
// asked for in each family — the IBANs themselves add nothing to a
// log line.
func (a AccountAccess) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("cards", len(a.Cards)),
		slog.Int("payments", len(a.Payments)),
		slog.Int("savings", len(a.Savings)),
		slog.Int("loans", len(a.Loans)),
	)
}

// Format prints, for every verb, the masked view that
// [AccountAccess.LogValue] gives slog.
func (a AccountAccess) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// LogValue implements [slog.LogValuer].
func (r CreateConsentRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "access", Value: r.Access.LogValue()},
		slog.String("consentType", string(r.ConsentType)),
		slog.Bool("recurringIndicator", r.RecurringIndicator),
		slog.String("validTo", r.ValidTo.String()),
		slog.Int("frequencyPerDay", r.FrequencyPerDay),
	)
}

// Format prints, for every verb, the masked view that
// [CreateConsentRequest.LogValue] gives slog.
func (r CreateConsentRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (c Consent) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "access", Value: c.Access.LogValue()},
		slog.String("consentType", string(c.ConsentType)),
		slog.String("consentStatus", string(c.ConsentStatus)),
		slog.Bool("recurringIndicator", c.RecurringIndicator),
		slog.String("validTo", c.ValidTo.String()),
	)
}

// Format prints, for every verb, the masked view that
// [Consent.LogValue] gives slog.
func (c Consent) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer]. Of TPPRedirectURI it shows only
// the scheme, host and port, and of an address of an app's own scheme
// only the scheme ("myapp://***"): the rest is the application's own and
// may tie the log line to one customer's session. "/***" after the host
// stands for a path, query or fragment; an address that does not parse,
// or of an app's own scheme without "//" ("myapp:done"), is "***".
func (o InitiationOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "psu", Value: o.PSU.LogValue()},
		slog.String("tppRedirectURI", redact.URL(o.TPPRedirectURI)),
	)
}

// Format prints, for every verb, the masked view that
// [InitiationOptions.LogValue] gives slog.
func (o InitiationOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// LogValue implements [slog.LogValuer].
func (r AccountsResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("accounts", len(r.Accounts)))
}

// Format prints, for every verb, the masked view that
// [AccountsResponse.LogValue] gives slog.
func (r AccountsResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (r BalancesResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "account", Value: r.Account.LogValue()},
		slog.Int("balances", len(r.Balances)),
	)
}

// Format prints, for every verb, the masked view that
// [BalancesResponse.LogValue] gives slog.
func (r BalancesResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. Transactions is nil on a page
// with no entries, so the count is read defensively.
func (r TransactionsResponse) LogValue() slog.Value {
	booked, pending := 0, 0
	if r.Transactions != nil {
		booked, pending = len(r.Transactions.Booked), len(r.Transactions.Pending)
	}
	return slog.GroupValue(
		slog.Attr{Key: "account", Value: r.Account.LogValue()},
		slog.Int("booked", booked),
		slog.Int("pending", pending),
	)
}

// Format prints, for every verb, the masked view that
// [TransactionsResponse.LogValue] gives slog.
func (r TransactionsResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (r AccountReport) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("booked", len(r.Booked)), slog.Int("pending", len(r.Pending)))
}

// Format prints, for every verb, the masked view that
// [AccountReport.LogValue] gives slog.
func (r AccountReport) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (r CreatePaymentRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "creditor", Value: r.Creditor.LogValue()},
		slog.Attr{Key: "creditorAccount", Value: r.CreditorAccount.LogValue()},
		slog.Attr{Key: "debtorAccount", Value: r.DebtorAccount.LogValue()},
		slog.String("amount", r.InstructedAmount.Value),
		slog.String("currency", r.InstructedAmount.Currency),
	)
}

// Format prints, for every verb, the masked view that
// [CreatePaymentRequest.LogValue] gives slog.
func (r CreatePaymentRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer].
func (p Payment) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "creditor", Value: p.Creditor.LogValue()},
		slog.Attr{Key: "creditorAccount", Value: p.CreditorAccount.LogValue()},
		slog.Attr{Key: "debtorAccount", Value: p.DebtorAccount.LogValue()},
		slog.String("amount", p.InstructedAmount.Value),
		slog.String("currency", p.InstructedAmount.Currency),
		slog.String("transactionStatus", string(p.TransactionStatus)),
	)
}

// Format prints, for every verb, the masked view that
// [Payment.LogValue] gives slog.
func (p Payment) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer]. PSUIPAddress is the
// customer's own IP — personal data in its own right — and it sits
// here as a plain field rather than inside [PSU], so it needs its own
// redaction. Of the consent id only the end is shown.
func (o AccountOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("consentId", maskConsentID(o.ConsentID)),
		slog.Bool("psuIPAddressSet", o.PSUIPAddress != ""),
	)
}

// Format prints, for every verb, the masked view that
// [AccountOptions.LogValue] gives slog.
func (o AccountOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// LogValue implements [slog.LogValuer].
func (o AccountsOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "account", Value: o.AccountOptions.LogValue()},
		slog.Bool("withBalance", o.WithBalance),
	)
}

// Format prints, for every verb, the masked view that
// [AccountsOptions.LogValue] gives slog.
func (o AccountsOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// LogValue implements [slog.LogValuer].
func (o TransactionsOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Attr{Key: "account", Value: o.AccountOptions.LogValue()},
		slog.String("bookingStatus", string(o.BookingStatus)),
		slog.String("dateFrom", o.DateFrom.String()),
		slog.String("dateTo", o.DateTo.String()),
		slog.Bool("pageIDSet", o.PageID != ""),
	)
}

// Format prints, for every verb, the masked view that
// [TransactionsOptions.LogValue] gives slog.
func (o TransactionsOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// LogValue implements [slog.LogValuer]. The request carries a named
// contact person with their phone and email, plus the company code —
// none of which belongs in a log.
func (r CertificateRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("organization", maskName(r.Organization)),
		slog.String("contactPerson", maskName(r.ContactPerson)),
		slog.Bool("phoneSet", r.Phone != ""),
		slog.Bool("emailSet", r.Email != ""),
		slog.String("edrpou", redactID(r.EDRPOU)),
		slog.Int("csrPEMBytes", len(r.CSRPEM)),
	)
}

// Format prints, for every verb, the masked view that
// [CertificateRequest.LogValue] gives slog.
func (r CertificateRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. An SCA redirect URL may carry
// a single-use authorisation parameter; whoever reads it from a log
// could reach the confirmation screen before the customer does. The
// spec does not say whether it does, so the link is not logged.
func (h Href) LogValue() slog.Value {
	return slog.GroupValue(slog.Bool("hrefSet", h.Href != ""))
}

// Format prints, for every verb, the masked view that
// [Href.LogValue] gives slog.
func (h Href) Format(f fmt.State, verb rune) { redact.Format(f, verb, h.LogValue()) }

// LogValue implements [slog.LogValuer], keeping the SCA links out of
// the log for the reason given on [Href.LogValue]. Of the authorisation id
// only its presence is logged.
func (r StartAuthorisationResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Bool("authorisationIdSet", r.AuthorisationID != ""),
		slog.String("scaStatus", string(r.SCAStatus)),
		slog.Bool("scaRedirectSet", r.Links.SCARedirect != nil),
		slog.Bool("scaStatusLinkSet", r.Links.SCAStatus != nil),
		slog.String("scaApproach", string(r.SCAApproach)),
		slog.Bool("locationSet", r.Location != ""),
	)
}

// Format prints, for every verb, the masked view that
// [StartAuthorisationResponse.LogValue] gives slog.
func (r StartAuthorisationResponse) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}
