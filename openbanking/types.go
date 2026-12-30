package openbanking

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// Berlin Group header names, for a hook or a transport of your own. The two
// that arrive on the response are also in the results: see "Response headers"
// in the package documentation.
const (
	HeaderRequestID                = "X-Request-ID"
	HeaderConsentID                = "Consent-ID"
	HeaderPSUID                    = "PSU-ID"
	HeaderPSUIDType                = "PSU-ID-Type"
	HeaderPSUCorporateID           = "PSU-Corporate-ID"
	HeaderPSUCorporateIDType       = "PSU-Corporate-ID-Type"
	HeaderPSUIPAddress             = "PSU-IP-Address"
	HeaderTPPRedirectURI           = "TPP-Redirect-URI"
	HeaderTPPSCAApproachPreference = "TPP-SCA-Approach-Preference"

	// HeaderASPSPSCAApproach is response-only: it tells which SCA
	// approach the bank actually picked for an authorisation.
	HeaderASPSPSCAApproach = "ASPSP-SCA-Approach"
	// HeaderLocation is response-only: the URI of the resource a 201
	// created.
	HeaderLocation = "Location"
)

// dateLayout is the ISO-8601 calendar-date layout the API uses for
// validTo, bookingDate and the dateFrom/dateTo query parameters.
const dateLayout = "2006-01-02"

// Date is a calendar date without a time zone, as the API encodes it
// ("2024-12-31"). It exists because time.Time marshals to RFC 3339 —
// sending that where the bank expects a plain date is a 400.
//
// The zero Date marshals to an empty string and is skipped by the
// query builders, which is how optional date filters are expressed.
//
// A Date made by [NewDate] or decoded from JSON holds midnight UTC of
// its day, so two Dates of the same day compare equal with ==. A Date
// converted directly from a time.Time (Date(t)) keeps the clock, and
// == on it compares instants; build Dates with NewDate instead.
//
// Which day an instant falls on depends on where it is read: 23:30
// UTC on 1 January is already 2 January in Kyiv. NewDate reads the
// day in t's own location, and the spec names no time zone for these
// fields. A server that runs in UTC and means the Ukrainian calendar
// day should say so, for example
// NewDate(time.Now().In(kyiv)), where kyiv is the location
// time.LoadLocation("Europe/Kyiv") returns. Where the host has no
// time zone database (a scratch or distroless image), import
// time/tzdata so that the load succeeds.
type Date time.Time

// NewDate returns the calendar day of t, as read in t's own location,
// without the clock part: NewDate(10:00 1 January) and
// NewDate(23:00 1 January) are the same Date. The zero time gives the
// zero Date.
func NewDate(t time.Time) Date {
	if t.IsZero() {
		return Date{}
	}
	y, m, d := t.Date()

	return Date(time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
}

// Time returns midnight UTC of the date, or the zero time for the zero
// Date. Read the day with [Date.String], or from Time().UTC(); do not
// convert the result to another zone: in any zone west of UTC,
// midnight UTC is still the previous day.
func (d Date) Time() time.Time {
	if d.IsZero() {
		return time.Time{}
	}
	y, m, day := time.Time(d).Date()

	return time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
}

// IsZero reports whether the date is unset.
func (d Date) IsZero() bool { return time.Time(d).IsZero() }

// String renders the date as the API spells it, or "" when unset.
func (d Date) String() string {
	if d.IsZero() {
		return ""
	}

	return time.Time(d).Format(dateLayout)
}

// MarshalJSON implements json.Marshaler.
func (d Date) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// UnmarshalJSON implements json.Unmarshaler. An empty string decodes
// to the zero Date rather than an error, so an unset optional date
// cannot fail the decoding of the whole response.
func (d *Date) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s == "" {
		*d = Date(time.Time{})

		return nil
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return err
	}
	*d = Date(t)

	return nil
}

// PaymentProduct is the {paymentProduct} path segment of the payment
// endpoints. It selects the rail the transfer travels on. A value other
// than the two constants is [ErrInvalidRequest], nothing sent.
type PaymentProduct string

// Possible PaymentProduct values.
const (
	// CreditTransfers — an ordinary SEP credit transfer.
	CreditTransfers PaymentProduct = "credit-transfers"
	// InstantCreditTransfers — SEP-instant (round the clock,
	// settled within seconds).
	InstantCreditTransfers PaymentProduct = "instant-credit-transfers"
)

// ConsentType is the granularity of an account-access consent.
type ConsentType string

// Possible ConsentType values.
const (
	// ConsentDetailed — the only type [Client.CreateConsent] accepts:
	// the TPP lists the exact accounts and rights it asks for.
	ConsentDetailed ConsentType = "detailed"
	// ConsentAccountList — may come back from [Client.Consent] for a
	// consent created outside this SDK; it cannot be requested.
	ConsentAccountList ConsentType = "accountList"
)

// ConsentStatus is the lifecycle state of an account-access consent.
type ConsentStatus string

// Possible ConsentStatus values.
const (
	// ConsentReceived — created, not authorised by the PSU yet.
	ConsentReceived ConsentStatus = "received"
	// ConsentRejected — the PSU declined the authorisation.
	ConsentRejected ConsentStatus = "rejected"
	// ConsentValid — authorised and usable for data calls.
	ConsentValid ConsentStatus = "valid"
	// ConsentExpired — validTo has passed.
	ConsentExpired ConsentStatus = "expired"
	// ConsentRevokedByPSU — the PSU withdrew it in their bank app.
	ConsentRevokedByPSU ConsentStatus = "revokedByPsu"
	// ConsentTerminatedByTPP — withdrawn via [Client.RevokeConsent].
	ConsentTerminatedByTPP ConsentStatus = "terminatedByTpp"
	// ConsentReplacedByTPP — superseded by a newer consent.
	ConsentReplacedByTPP ConsentStatus = "replacedByTpp"
)

// IsValid reports whether the consent can be used for the account calls:
// valid. A value the SDK does not know is not taken as valid.
func (s ConsentStatus) IsValid() bool { return s == ConsentValid }

// IsFinal reports whether the consent can no longer become valid: rejected,
// expired, revokedByPsu, terminatedByTpp or replacedByTpp. received is not
// final, and neither is valid, which ends later, nor a value the SDK does not
// know. So a poll after [Client.StartConsentAuthorisation] goes on until
// IsValid or IsFinal, with a time limit of its own.
//
// The spec (components/schemas/consentStatus) lists the values and does not
// say which are final.
func (s ConsentStatus) IsFinal() bool {
	switch s {
	case ConsentRejected, ConsentExpired, ConsentRevokedByPSU, ConsentTerminatedByTPP, ConsentReplacedByTPP:
		return true
	default:
		return false
	}
}

// AccessRight is a single permission granted on one account inside a
// consent.
type AccessRight string

// Possible AccessRight values.
const (
	// AccessAccountDetails — the spec lists the code without saying
	// what it unlocks.
	AccessAccountDetails AccessRight = "accountDetails"
	// AccessBalances unlocks [Client.Balances].
	AccessBalances AccessRight = "balances"
	// AccessTransactions unlocks [Client.Transactions].
	AccessTransactions AccessRight = "transactions"
)

// BalanceType is the kind of balance a [Balance] carries. The spec
// declares exactly one value today.
type BalanceType string

// Possible BalanceType values.
const (
	// BalanceInterimAvailable — the amount available to spend right
	// now, intraday and not yet booked.
	BalanceInterimAvailable BalanceType = "interimAvailable"
)

// BookingStatus filters the statement by how settled its entries are.
// It is a mandatory query parameter of [Client.Transactions], which takes
// only these values.
type BookingStatus string

// Possible BookingStatus values.
const (
	// BookingBooked — settled entries only.
	BookingBooked BookingStatus = "booked"
	// BookingPending — authorised but not yet settled.
	BookingPending BookingStatus = "pending"
	// BookingBoth — booked and pending together.
	BookingBoth BookingStatus = "both"
)

// SCAStatus is the state of one strong-customer-authentication
// process (a consent authorisation or a payment authorisation).
type SCAStatus string

// Possible SCAStatus values.
const (
	// SCAStarted — the PSU has not finished authenticating yet.
	SCAStarted SCAStatus = "started"
	// SCAFinalised — authentication succeeded; the resource moves on.
	SCAFinalised SCAStatus = "finalised"
	// SCAFailed — authentication was declined or timed out.
	SCAFailed SCAStatus = "failed"
)

// IsFinal reports whether the authentication is over and a poll of it
// ends here: finalised or failed. started is not final, and neither is a
// value the SDK does not know. It says how the authentication ended, not
// what became of the payment: that is [TransactionStatus.IsFinal].
func (s SCAStatus) IsFinal() bool {
	return s == SCAFinalised || s == SCAFailed
}

// SCAApproach is how the PSU is taken through authentication.
//
// For payment authorisation the spec fixes it by the PSU's type and
// treats the TPP-SCA-Approach-Preference header only as a hint:
// natural persons and sole proprietors get only [SCARedirect], legal
// entities only [SCADecoupled]. The spec states no such rule for
// consent authorisation, which has no preference header.
type SCAApproach string

// Possible SCAApproach values.
const (
	// SCARedirect — the TPP sends the PSU to _links.scaRedirect.
	SCARedirect SCAApproach = "REDIRECT"
	// SCADecoupled — the PSU confirms in their own banking app and the
	// TPP polls the SCA status. For payment authorisation the spec says
	// scaRedirect is present only under REDIRECT.
	SCADecoupled SCAApproach = "DECOUPLED"
)

// TransactionStatus is the ISO 20022 state of an initiated payment.
type TransactionStatus string

// Possible TransactionStatus values.
const (
	// StatusReceived (RCVD) — accepted for processing.
	StatusReceived TransactionStatus = "RCVD"
	// StatusRejected (RJCT) — refused; the money never moved.
	StatusRejected TransactionStatus = "RJCT"
	// StatusAcceptedSettlementCompleted (ACSC) — debited from the
	// payer's account. It may be the last status reported: see
	// [TransactionStatus.IsFinal].
	StatusAcceptedSettlementCompleted TransactionStatus = "ACSC"
	// StatusAcceptedCreditSettlementCompleted (ACCC) — credited to
	// the beneficiary's account.
	StatusAcceptedCreditSettlementCompleted TransactionStatus = "ACCC"
	// StatusCancelled (CANC) — cancelled, e.g. via
	// [Client.CancelPayment].
	StatusCancelled TransactionStatus = "CANC"
)

// IsFinal reports whether a poll of the payment ends here: debited
// (ACSC), credited (ACCC), rejected (RJCT) or cancelled (CANC). RCVD is
// not final, and neither is a value the SDK does not know, since the bank
// may add statuses.
//
// The spec (components/schemas/transactionStatus) describes the five
// values and does not say which are final. ACSC is counted as final
// although ACCC may follow it: ACSC is the payer's side of the transfer,
// and the spec does not promise that ACCC is reported, so a loop that
// waits for ACCC may not end. A caller that needs the credit confirmed
// polls on past ACSC for [StatusAcceptedCreditSettlementCompleted], with
// a time limit of its own.
func (s TransactionStatus) IsFinal() bool {
	return s.IsDebited() || s == StatusRejected || s == StatusCancelled
}

// IsDebited reports whether the money has left the payer's account: ACSC
// or ACCC. A value the SDK does not know is not taken as debited.
func (s TransactionStatus) IsDebited() bool {
	return s == StatusAcceptedSettlementCompleted || s == StatusAcceptedCreditSettlementCompleted
}

// PSUIDType is the type of identifier carried in the PSU-ID /
// PSU-Corporate-ID headers. The spec declares a single value.
type PSUIDType string

// PSUIDTypeIBAN — the PSU is identified by one of their IBANs.
const PSUIDTypeIBAN PSUIDType = "IBAN"

// CreditorIDType classifies [Creditor.CreditorID].
type CreditorIDType string

// Possible CreditorIDType values. The spec gives the expected
// [Creditor.CreditorID] format for USRC, RNRCT, PSPT and OT only; the
// remaining codes are listed without a description.
const (
	// CreditorRNRCT — РНОКПП, an individual taxpayer number: exactly
	// 10 digits, not all zeros.
	CreditorRNRCT CreditorIDType = "RNRCT"
	// CreditorPassport — a Ukrainian passport without separators:
	// either a booklet's series and number (2 uppercase Ukrainian
	// letters and 6 digits, e.g. "АВ874562") or an ID card number
	// (9 digits).
	CreditorPassport CreditorIDType = "PSPT"
	// CreditorOther — despite the constant's name, the spec uses OT
	// for a foreign travel passport: series and number without
	// separators, 2 uppercase Latin letters and 6 digits (e.g.
	// "FE123456").
	CreditorOther CreditorIDType = "OT"
	// CreditorUnknown — the identifier type is not known.
	CreditorUnknown CreditorIDType = "UNKN"
	// CreditorUSRC — ЄДРПОУ, a legal entity registration code: exactly
	// 8 digits, not all zeros.
	CreditorUSRC CreditorIDType = "USRC"
	// CreditorTransit — a transit account identifier.
	CreditorTransit CreditorIDType = "TRAN"
	// CreditorNotApplicable — no identifier applies.
	CreditorNotApplicable CreditorIDType = "NA"
)

// Href is the Berlin Group HAL link object: a bare {"href": "..."}.
type Href struct {
	Href string `json:"href"`
}

// Amount is a monetary value in the currency of the account.
//
// The bank encodes the number as a decimal string with a dot
// separator (up to 14 integer and 3 fractional digits), so the SDK
// keeps it a string: a float64 would silently round, and the repo's
// money.Money is a minor-unit integer with no room for the third
// decimal this API allows. [Amount.Money] converts it when it fits. The field is named Value to avoid the
// stutter of Amount.Amount; the wire tag is the spec's "amount".
type Amount struct {
	// Currency is the ISO 4217 alpha-3 code, e.g. "UAH".
	Currency string `json:"currency"`
	// Value is the number as text, e.g. "100.02".
	Value string `json:"amount"`
}

// UnmarshalJSON implements json.Unmarshaler. The spec makes both fields
// texts; a number is kept as it was written, and a value of any other type
// leaves the field empty.
func (a *Amount) UnmarshalJSON(data []byte) error {
	r := struct {
		Currency lenient.Text `json:"currency"`
		Value    lenient.Text `json:"amount"`
	}{lenient.Text(a.Currency), lenient.Text(a.Value)}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*a = Amount{Currency: string(r.Currency), Value: string(r.Value)}

	return nil
}

// Account identifies an account inside a consent request.
type Account struct {
	IBAN     string `json:"iban,omitempty"`
	Currency string `json:"currency,omitempty"`
}

// AccountAccessRights asks for (or reports) a set of rights on one
// account.
type AccountAccessRights struct {
	Account Account       `json:"account"`
	Rights  []AccessRight `json:"rights"`
}

// AccountAccess groups the requested rights by product family. Every
// group is optional; leaving one empty asks for nothing on it.
type AccountAccess struct {
	// Cards — card accounts.
	Cards []AccountAccessRights `json:"cards,omitempty"`
	// Payments — current accounts.
	Payments []AccountAccessRights `json:"payments,omitempty"`
	// Savings — savings accounts ("banky"/deposits).
	Savings []AccountAccessRights `json:"savings,omitempty"`
	// Loans — credit accounts.
	Loans []AccountAccessRights `json:"loans,omitempty"`
}

// AccountDetails is one account as [Client.Accounts] returns it.
// Balances can be filled when the call set
// [AccountsOptions.WithBalance]; the spec does not say how that
// interacts with the rights the consent granted.
type AccountDetails struct {
	// ResourceID is the {accountId} used by [Client.Balances] and
	// [Client.Transactions]. It is not the IBAN. The spec says
	// nothing about how long it stays valid or whether it is shared
	// across consents — re-read it from [Client.Accounts] rather
	// than storing it indefinitely.
	ResourceID string    `json:"resourceId"`
	IBAN       string    `json:"iban,omitempty"`
	Currency   string    `json:"currency"`
	Product    string    `json:"product,omitempty"`
	Balances   []Balance `json:"balances,omitempty"`
}

// AccountReference echoes which account a balance or statement
// response belongs to.
type AccountReference struct {
	IBAN     string `json:"iban,omitempty"`
	Currency string `json:"currency,omitempty"`
	Product  string `json:"product,omitempty"`
}

// UnmarshalJSON implements json.Unmarshaler. A number in place of a text is
// kept as it was written, and a value of any other type leaves the field
// empty.
func (a *AccountReference) UnmarshalJSON(data []byte) error {
	r := struct {
		IBAN     lenient.Text `json:"iban"`
		Currency lenient.Text `json:"currency"`
		Product  lenient.Text `json:"product"`
	}{lenient.Text(a.IBAN), lenient.Text(a.Currency), lenient.Text(a.Product)}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*a = AccountReference{IBAN: string(r.IBAN), Currency: string(r.Currency), Product: string(r.Product)}

	return nil
}

// PaymentAccountReference names the payer or beneficiary account of a
// payment. Unlike [AccountReference] it carries no product name.
type PaymentAccountReference struct {
	IBAN     string `json:"iban,omitempty"`
	Currency string `json:"currency,omitempty"`
}

// Balance is a single balance of an account.
type Balance struct {
	BalanceAmount Amount      `json:"balanceAmount"`
	BalanceType   BalanceType `json:"balanceType"`
	// CreditLimitIncluded reports whether the credit limit is part of
	// BalanceAmount — decisive for card accounts, where the available
	// amount otherwise looks larger than the customer's own money.
	CreditLimitIncluded bool `json:"creditLimitIncluded,omitempty"`
}

// Party is a counterparty of a statement entry.
type Party struct {
	Name string `json:"name,omitempty"`
}

// UnmarshalJSON implements json.Unmarshaler. A number in Name is kept as it
// was written, and a value of any other type leaves it empty.
func (p *Party) UnmarshalJSON(data []byte) error {
	r := struct {
		Name lenient.Text `json:"name"`
	}{lenient.Text(p.Name)}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	p.Name = string(r.Name)

	return nil
}

// Creditor is the beneficiary of a payment. All three fields are
// mandatory when initiating one.
//
// CreditorID must match the format the spec sets for CreditorIDType;
// see the [CreditorIDType] constants (ЄДРПОУ for USRC, РНОКПП for
// RNRCT, passport or ID card for PSPT, foreign passport for OT). The other
// three types have no format there; [Client.CreatePayment] only refuses a
// CreditorID that is empty or whitespace only for them. Name is at most 140
// characters, and not blank either.
type Creditor struct {
	Name           string         `json:"name"`
	CreditorID     string         `json:"creditorId"`
	CreditorIDType CreditorIDType `json:"creditorIdType"`
}

// CardTransactionDetails carries the card-specific attributes of a
// statement entry.
type CardTransactionDetails struct {
	// TransactionDateTime is RFC 3339 with nanoseconds. One that does not
	// parse is left zero.
	TransactionDateTime time.Time `json:"transactionDateTime,omitzero"`
	// TradeName is the merchant's trading name.
	TradeName string `json:"tradeName,omitempty"`
	// MerchantCategoryCode is the four-digit MCC; see the repo's mcc
	// package for the lookup table.
	MerchantCategoryCode string `json:"merchantCategoryCode,omitempty"`
}

// UnmarshalJSON implements json.Unmarshaler. The fields are read leniently:
// see [Transaction.UnmarshalJSON].
func (d *CardTransactionDetails) UnmarshalJSON(data []byte) error {
	r := struct {
		TransactionDateTime  lenientTime  `json:"transactionDateTime"`
		TradeName            lenient.Text `json:"tradeName"`
		MerchantCategoryCode lenient.Text `json:"merchantCategoryCode"`
	}{lenientTime(d.TransactionDateTime), lenient.Text(d.TradeName), lenient.Text(d.MerchantCategoryCode)}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*d = CardTransactionDetails{
		TransactionDateTime:  time.Time(r.TransactionDateTime),
		TradeName:            string(r.TradeName),
		MerchantCategoryCode: string(r.MerchantCategoryCode),
	}

	return nil
}

// Transaction is one statement entry.
type Transaction struct {
	TransactionID string `json:"transactionId,omitempty"`
	// BookingDate is zero when the bank sent none or one that does not
	// parse.
	BookingDate       Date   `json:"bookingDate,omitzero"`
	TransactionAmount Amount `json:"transactionAmount"`
	Creditor          *Party `json:"creditor,omitempty"`
	Debtor            *Party `json:"debtor,omitempty"`
	// CardTransaction is present for card entries only.
	CardTransaction *CardTransactionDetails `json:"cardTransaction,omitempty"`
	// RemittanceInformationUnstructured is the payment purpose. The
	// spec pins it to exactly one element, but keeps it an array —
	// the SDK does not flatten it, so the wire shape round-trips.
	RemittanceInformationUnstructured []string `json:"remittanceInformationUnstructured,omitempty"`
}

// UnmarshalJSON implements json.Unmarshaler. A page is decoded as a whole, so
// an error in one field would cost the caller every other row of it. So a
// field of another type than the spec's is read as far as it can be: a number
// in place of a text is kept as it was written, a purpose that is a text
// becomes a list of that text, and anything else, like a BookingDate that does
// not parse, leaves the field empty. An empty TransactionAmount.Value is an
// amount that could not be read, never a zero. A row that is not an object is
// an error.
func (t *Transaction) UnmarshalJSON(data []byte) error {
	r := struct {
		TransactionID     lenient.Text                          `json:"transactionId"`
		BookingDate       lenientDate                           `json:"bookingDate"`
		TransactionAmount lenientObject[Amount]                 `json:"transactionAmount"`
		Creditor          lenientObject[Party]                  `json:"creditor"`
		Debtor            lenientObject[Party]                  `json:"debtor"`
		CardTransaction   lenientObject[CardTransactionDetails] `json:"cardTransaction"`
		Remittance        lenientTexts                          `json:"remittanceInformationUnstructured"`
	}{
		lenient.Text(t.TransactionID), lenientDate(t.BookingDate),
		lenientObject[Amount]{&t.TransactionAmount},
		lenientObject[Party]{t.Creditor}, lenientObject[Party]{t.Debtor},
		lenientObject[CardTransactionDetails]{t.CardTransaction},
		t.RemittanceInformationUnstructured,
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*t = Transaction{
		TransactionID: string(r.TransactionID), BookingDate: Date(r.BookingDate),
		Creditor: r.Creditor.value, Debtor: r.Debtor.value, CardTransaction: r.CardTransaction.value,
		RemittanceInformationUnstructured: r.Remittance,
	}
	if r.TransactionAmount.value != nil {
		t.TransactionAmount = *r.TransactionAmount.value
	}

	return nil
}

// lenientObject is an object of a statement row; value is nil when there is
// none.
type lenientObject[T any] struct{ value *T }

// UnmarshalJSON never fails: what is not an object leaves no value.
func (o *lenientObject[T]) UnmarshalJSON(data []byte) error {
	var v T
	if o.value != nil {
		v = *o.value
	}
	o.value = nil
	if string(data) != "null" && json.Unmarshal(data, &v) == nil {
		o.value = &v
	}

	return nil
}

// lenientTexts is a list of texts of a statement row.
type lenientTexts []string

// UnmarshalJSON never fails: a text or a number alone is a list of one, and
// what is neither that nor a list leaves none.
func (l *lenientTexts) UnmarshalJSON(data []byte) error {
	*l = nil
	var list []lenient.Text
	if json.Unmarshal(data, &list) != nil {
		var one lenient.Text
		if json.Unmarshal(data, &one) != nil || one == "" {
			return nil
		}
		list = []lenient.Text{one}
	}
	for _, text := range list {
		*l = append(*l, string(text))
	}

	return nil
}

// lenientDate is a [Date] of a statement row. Date itself refuses a
// malformed value, which is right for the end of a consent.
type lenientDate Date

// UnmarshalJSON never fails: what is not a date leaves the zero value.
func (d *lenientDate) UnmarshalJSON(data []byte) error {
	var v Date
	if json.Unmarshal(data, &v) != nil {
		v = Date{}
	}
	*d = lenientDate(v)

	return nil
}

// lenientTime is a time of a statement row, read as [lenientDate] is.
type lenientTime time.Time

// UnmarshalJSON never fails: what is not a time leaves the zero value.
func (t *lenientTime) UnmarshalJSON(data []byte) error {
	var v time.Time
	if json.Unmarshal(data, &v) != nil {
		v = time.Time{}
	}
	*t = lenientTime(v)

	return nil
}

// AccountReportLinks paginates a statement.
type AccountReportLinks struct {
	// First links to the first page of the statement.
	First *Href `json:"first,omitempty"`
	// Next is present only while further pages exist; its href
	// carries the pageId to feed back into
	// [TransactionsOptions.PageID].
	Next *Href `json:"next,omitempty"`
}

// UnmarshalJSON implements json.Unmarshaler. It never fails, so that the rows
// of the page are kept: a First that is not a link is left out, and a Next
// that is not one, or links that are not an object, give a Next without an
// address, for which [Client.Transactions] returns [ErrUnreadablePageLink].
func (l *AccountReportLinks) UnmarshalJSON(data []byte) error {
	var r struct {
		First lenientObject[Href] `json:"first"`
		Next  json.RawMessage     `json:"next"`
	}
	r.First.value = l.First
	if json.Unmarshal(data, &r) != nil {
		*l = AccountReportLinks{Next: &Href{}}

		return nil
	}
	l.First = r.First.value
	switch {
	case r.Next == nil:
	case string(r.Next) == "null":
		l.Next = nil
	default:
		next := &Href{}
		if json.Unmarshal(r.Next, next) != nil {
			next.Href = ""
		}
		l.Next = next
	}

	return nil
}

// AccountReport is one page of a statement.
// [TransactionsOptions.BookingStatus] asks for one of the lists or both.
type AccountReport struct {
	// Booked holds the settled entries.
	Booked TransactionList `json:"booked,omitempty"`
	// Pending holds the entries that are not settled yet. This is where
	// the Berlin Group standard puts them. The bank's documentation does
	// not name the list, although bookingStatus takes "pending" and
	// "both", so an empty one does not prove that there are none.
	Pending TransactionList    `json:"pending,omitempty"`
	Links   AccountReportLinks `json:"_links,omitzero"`
}

// ClientMessage is one entry of the apiClientMessages array the bank
// returns with 4xx/5xx responses, or of the tppMessages array, the name
// the Berlin Group standard gives it. See [Messages].
type ClientMessage struct {
	// Category is the severity, e.g. "ERROR".
	Category string `json:"category"`
	// Code is the machine-readable reason, e.g. "BAD_REQUEST" or
	// [CodeCurrencyMismatch].
	Code string `json:"code"`
	// Text is the human-readable explanation; for
	// [CodeCurrencyMismatch] it names both currencies.
	Text string `json:"text,omitempty"`
}

// CodeCurrencyMismatch is the only error code the spec spells out: the
// currency of the account or card does not match the one the request
// asked for. [ClientMessage.Text] then carries both currencies.
const CodeCurrencyMismatch = "CURRENCY_MISMATCH"

// clientMessageWire is the JSON shape of one [ClientMessage], with the
// code read by [lenient.Text]: a number stays as the text it was written
// with.
type clientMessageWire struct {
	Category string       `json:"category"`
	Code     lenient.Text `json:"code"`
	Text     string       `json:"text"`
}

// messageOf reads one entry of a list of messages. ok is false for an
// entry that is not an object (a number, a string, null, a list): it
// carries no message, so it is skipped rather than returned as an empty
// one. A field of an unexpected type is left empty and the other fields
// of the entry stay.
func messageOf(raw json.RawMessage) (m ClientMessage, ok bool) {
	if !bytes.HasPrefix(raw, []byte{'{'}) {
		return ClientMessage{}, false
	}
	var wire clientMessageWire
	// raw is a complete object, because the envelope was checked as
	// valid JSON before it was split. The only error left is a field of
	// another type, and it leaves the rest decoded.
	_ = json.Unmarshal(raw, &wire)

	return ClientMessage{Category: wire.Category, Code: string(wire.Code), Text: wire.Text}, true
}

// messagesOf reads the entries of one list of an error body, each on its
// own: one that is not an object is skipped, and no entry is a reason to
// refuse the list. A field that is missing or not a list gives nil.
func messagesOf(field json.RawMessage) []ClientMessage {
	var list []json.RawMessage
	if json.Unmarshal(field, &list) != nil || list == nil {
		return nil
	}
	msgs := make([]ClientMessage, 0, len(list))
	for _, raw := range list {
		if m, ok := messageOf(raw); ok {
			msgs = append(msgs, m)
		}
	}

	return msgs
}

// Messages extracts the messages of a failed call from its body. It
// returns nil when err is not a [monobank.APIError] or its body is
// not the Open Banking error envelope, so it is safe to call on any
// error:
//
//	if msgs := openbanking.Messages(err); len(msgs) > 0 {
//		log.Println(msgs[0].Code, msgs[0].Text)
//	}
//
// The first message is also in [monobank.APIError.ErrorCode] and
// [monobank.APIError.ErrorDescription], and the text of the error is made of
// these two: "CURRENCY_MISMATCH: Currency mismatch: expected UAH, got USD".
// When the body has no message, the text says so; the body itself stays in
// [monobank.APIError.Body].
//
// The spec gives the bodies of 400, 401 and 500 one list,
// apiClientMessages, and never mentions tppMessages, the name of the same
// list in the Berlin Group standard. Messages reads both: it returns the
// entries of apiClientMessages when at least one of them is an object, and
// those of tppMessages otherwise. The two lists are not merged.
//
// A field of an unexpected type does not cost the caller the rest of the
// list. A number in Code is kept as the text it was written with, and
// Category, Text and a Code of any other type are left empty. An entry
// that is not an object is skipped, so when neither list has an object the
// result is an empty list, not nil. A body that is not a complete JSON
// object, or in which neither field is a list, gives nil. The names of the
// two fields are matched exactly, and the last value of a repeated one
// counts.
//
// The typed [monobank.APIError] (status code, raw body) remains
// reachable through errors.As, and the usual sentinels —
// [monobank.ErrUnauthorized], [monobank.ErrNotFound],
// [monobank.ErrTooManyRequests] — still match via errors.Is.
func Messages(err error) []ClientMessage {
	var apiErr *monobank.APIError
	if !errors.As(err, &apiErr) {
		return nil
	}

	return messagesIn(apiErr.Body)
}

// messagesIn is [Messages] for the body itself.
func messagesIn(body []byte) []ClientMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return nil
	}
	msgs := messagesOf(fields["apiClientMessages"])
	if len(msgs) > 0 {
		return msgs
	}
	if tpp := messagesOf(fields["tppMessages"]); tpp != nil {
		return tpp
	}

	return msgs
}

// PSU describes the payment-service user the TPP acts for. The fields
// become the Berlin Group PSU-* request headers.
//
// Which of them the bank needs depends on the customer: a natural person
// or sole proprietor is identified by ID/IDType, a legal entity by
// CorporateID/CorporateIDType. IPAddress is the address of the PSU's own
// device and is mandatory when creating a consent or a payment;
// forwarding your own server's address instead makes the field
// meaningless.
//
// The spec types PSU-IP-Address as format: ipv4 everywhere, so the SDK
// sends only IPv4: an IPv4-mapped IPv6 address (::ffff:203.0.113.7) goes
// out as the IPv4 one, and any other IPv6 address, or text that is not an
// address, is [ErrInvalidRequest] with nothing sent. Whether the bank
// takes IPv6 is an open question to it; the check stays as the spec says
// until it is answered.
//
// ID and CorporateID are IBANs, the only type the spec has: one that does
// not match [A-Z]{2}[0-9]{2}[a-zA-Z0-9]{1,30}, or a type other than
// [PSUIDTypeIBAN], is [ErrInvalidRequest] too. All four may be empty; the
// header is then left out. An id without its type is sent with
// [PSUIDTypeIBAN], so the type need not be set; a type without its id names
// nobody and is [ErrInvalidRequest].
type PSU struct {
	ID              string
	IDType          PSUIDType
	CorporateID     string
	CorporateIDType PSUIDType
	IPAddress       string
}

// apply writes the non-empty PSU fields onto an outgoing request.
func (p PSU) apply(h http.Header) {
	setIfNotEmpty(h, HeaderPSUID, p.ID)
	setIfNotEmpty(h, HeaderPSUIDType, string(p.IDType))
	setIfNotEmpty(h, HeaderPSUCorporateID, p.CorporateID)
	setIfNotEmpty(h, HeaderPSUCorporateIDType, string(p.CorporateIDType))
	setIfNotEmpty(h, HeaderPSUIPAddress, p.IPAddress)
}

// InitiationOptions carries the headers shared by the two requests
// that start an SCA flow — [Client.CreateConsent] and
// [Client.CreatePayment].
type InitiationOptions struct {
	// PSU identifies the customer; PSU.IPAddress is mandatory for
	// both requests and its absence is reported as
	// [ErrMissingPSUIPAddress].
	PSU PSU
	// TPPRedirectURI is where the bank returns the PSU after a
	// REDIRECT authorisation. It is optional in the spec, but a
	// REDIRECT flow without it strands the customer in the bank's UI.
	//
	// It has to be an absolute URI and is sent as given, so the text is
	// checked by RFC 3986. A URI is ASCII: percent-encode other characters
	// in the path and the query, and write a host that is not ASCII in
	// punycode. Refused anywhere in it are whitespace, control characters,
	// a backslash and " < > ^ ` { | }, as well as [ and ], except around an
	// IPv6 address as the host ("https://[2001:db8::1]/done"). A % has to
	// start an escape of two hex digits, and a port is at most 65535.
	// http and https need "//" and a host, without a percent escape in it
	// and with at most one @ before the path. An address of an app's own
	// scheme needs no host: "myapp:done" and
	// "com.example.app:/oauth2redirect" are accepted. The error is
	// [ErrInvalidRequest]; it names the first broken rule and does not
	// repeat the address.
	//
	// Use the application's own address, not one taken from user input:
	// the SDK does not limit the scheme, as the spec does not, so
	// "javascript:", "file:" and "data:" are accepted too. Write the
	// scheme out: "localhost:8080/cb" is read as an address of the scheme
	// "localhost" and accepted, where "http://localhost:8080/cb" is meant.
	TPPRedirectURI string
}

// AccountOptions carries the headers every account-information call
// needs.
type AccountOptions struct {
	// ConsentID is the id from [CreateConsentResponse]. It is
	// mandatory. An empty or whitespace-only value gives
	// [ErrMissingConsentID] before the request leaves the process.
	ConsentID string
	// PSUIPAddress is optional here and should be set only when the
	// call is driven by a PSU sitting in front of the TPP's UI
	// (as opposed to a background refresh).
	// It has to be IPv4, as in [PSU]. Without an address the request
	// looks like a background refresh.
	PSUIPAddress string
}

// apply writes the account-information headers onto a request.
func (o AccountOptions) apply(h http.Header) {
	h.Set(HeaderConsentID, o.ConsentID)
	setIfNotEmpty(h, HeaderPSUIPAddress, o.PSUIPAddress)
}

// AccountsOptions parameterises [Client.Accounts].
type AccountsOptions struct {
	AccountOptions
	// WithBalance asks the bank to embed [AccountDetails.Balances].
	// The spec does not state how it interacts with the rights the
	// consent granted, so do not assume every listed account comes
	// back with a balance.
	WithBalance bool
}

// TransactionsOptions parameterises [Client.Transactions].
type TransactionsOptions struct {
	AccountOptions
	// BookingStatus is mandatory — see [ErrMissingBookingStatus].
	BookingStatus BookingStatus
	// DateFrom and DateTo bound the period; the zero [Date] omits the
	// bound and lets the bank apply its own default window. Built
	// from time.Now(), a bound is the day in the server's time zone;
	// see [Date] for how to pick the zone.
	DateFrom Date
	DateTo   Date
	// PageID continues a previous page. Take it from the pageId query
	// parameter of [AccountReportLinks.Next] rather than building it
	// by hand — it is an opaque cursor.
	PageID string
}

// AuthorisationOptions parameterises
// [Client.StartPaymentAuthorisation].
type AuthorisationOptions struct {
	// SCAApproachPreference is a hint, not an instruction: the bank
	// overrides it with the approach that fits the customer type (see
	// [SCAApproach]). Leave it empty to accept the default. A value the
	// spec does not list is [ErrInvalidRequest].
	SCAApproachPreference SCAApproach
}

// setIfNotEmpty avoids sending empty optional headers, which some
// gateways treat differently from an absent one.
func setIfNotEmpty(h http.Header, name, value string) {
	if value != "" {
		h.Set(name, value)
	}
}

// CurrencyCode returns the amount's currency as the SDK's typed
// [currency.Code]. Open Banking spells currencies alpha-3 ("UAH")
// while the rest of the bank's APIs send the ISO 4217 number, so the
// field stays a string on the wire and the conversion is offered
// here. ok=false for a code the SDK does not know.
func (a Amount) CurrencyCode() (currency.Code, bool) {
	return currency.FromAlpha3(a.Currency)
}

// Money returns the amount as [money.Money], exactly or not at all. ok is
// false for a currency the SDK does not know, for a Value that does not match
// the spec's pattern (an empty one of a statement entry that could not be read
// too), and for one with a part smaller than the currency's minor unit: the
// API allows three decimals, so "1.005" UAH has no exact form, while "1.500"
// is 150 kopecks.
func (a Amount) Money() (m money.Money, ok bool) {
	code, known := a.CurrencyCode()
	if !known || !amountPattern.MatchString(a.Value) {
		return money.Money{}, false
	}
	value := a.Value
	if strings.Contains(value, ".") {
		value = strings.TrimRight(value, "0")
	}
	m, err := money.ParseMajor(value, code)

	return m, err == nil
}

// MCCCode returns the typed MCC of a card entry, for chaining
// .Category() the way [bank.Transaction.MCCCode] does. The wire field
// is a string of exactly four characters per the spec, so anything but
// four ASCII digits ("12", "+123") comes back as Code(0), which
// Category() folds into [mcc.CategoryUnknown]. "0000" is Code(0) too.
func (d CardTransactionDetails) MCCCode() mcc.Code {
	s := d.MerchantCategoryCode
	if len(s) != 4 {
		return mcc.Code(0)
	}
	// Not strconv.Atoi: it takes a sign, and "+123" is four bytes long.
	n := 0
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return mcc.Code(0)
		}
		n = n*10 + int(c-'0')
	}

	return mcc.Code(n)
}
