package business

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// DocumentType is the kind of ID document a salary contact / recipient can
// be identified by when an ІПН (РНОКПП) is not provided.
type DocumentType string

// Possible DocumentType values.
const (
	OldPassport     DocumentType = "OLD_PASSPORT"
	IDCard          DocumentType = "ID_CARD"
	ForeignPassport DocumentType = "FOREIGN_PASSPORT"
)

// Account is one of the company's IBAN-addressed accounts. Currency is the
// ISO-4217 numeric code (980 = UAH, 840 = USD, 978 = EUR). Balance is in
// units of that currency (not coins) — corp-api represents money as a
// decimal number, so this is float64. For a typed [money.Money] use
// [Account.BalanceMoneyChecked], which converts exactly or returns an
// error, or [Account.BalanceMoney], which rounds.
type Account struct {
	IBAN     string  `json:"iban"`
	Currency int     `json:"currency"`
	Balance  float64 `json:"balance"`
}

// BalanceMoney returns Balance as a typed [money.Money] (minor
// units, currency attached), converted by [money.FromMajor]. The
// minor-per-major scale comes from the currency itself: 100 for
// UAH/USD/EUR, 1 for JPY/KRW, 1000 for KWD and so on. Rounded to
// the nearest minor unit, half away from zero (1.005 UAH is 101).
// A balance that does not fit in int64 saturates at math.MaxInt64 or
// math.MinInt64, and NaN gives 0.
func (a Account) BalanceMoney() money.Money {
	return money.FromMajor(a.Balance, currency.Code(a.Currency))
}

// BalanceMoneyChecked returns Balance as a [money.Money] in minor
// units, converted without rounding. It returns an error instead of a
// guess: [ErrUnknownCurrency] for a code that ISO 4217 neither lists nor
// withdrew since 2017 (LTL was withdrawn earlier) or gives no minor unit
// (XAU, XXX), an error when Balance has more
// fraction digits than the currency (1.005 UAH), and an error wrapping
// [money.ErrOverflow] when Balance is too large for a float64 to hold
// every minor unit exactly (2^52 minor units, about 45 trillion UAH),
// because past that two balances the bank tells apart can decode to the
// same float64.
func (a Account) BalanceMoneyChecked() (money.Money, error) {
	return exactMoney(a.Balance, currency.Code(a.Currency))
}

// BalancePoint is a single day's balance from the account-history series.
type BalancePoint struct {
	Date    string  `json:"date"` // YYYY-MM-DD
	Balance float64 `json:"balance"`
	IsFinal bool    `json:"isFinal"`
}

// Money returns Balance as a [money.Money]. The currencyCode of this
// BalancePoint is inherited from the parent [Client.AccountBalances]
// call — pass it explicitly (from Account.Currency). The minor-unit
// scale is taken from the supplied currency, and the conversion rounds
// and saturates as [Account.BalanceMoney] does.
func (b BalancePoint) Money(code currency.Code) money.Money {
	return money.FromMajor(b.Balance, code)
}

// MoneyChecked is [BalancePoint.Money] that converts without rounding
// and returns an error instead of a guess, as
// [Account.BalanceMoneyChecked] does.
func (b BalancePoint) MoneyChecked(code currency.Code) (money.Money, error) {
	return exactMoney(b.Balance, code)
}

// ErrUnknownCurrency is returned by [Account.BalanceMoneyChecked],
// [BalancePoint.MoneyChecked] and [WebhookPayment.AmountMoney] for a
// currency they do not convert, so that an amount is not scaled by a guess.
var ErrUnknownCurrency = errors.New("business: currency with an unknown number of decimals")

// hasCheckedDecimals reports whether ISO 4217 gives code a minor unit,
// so that [currency.Code.Decimals] is not a guess. Package currency names
// exactly the codes of List One and those withdrawn since 2017, whose
// minor units are known too; the ones it names that have no minor unit are
// excluded here.
func hasCheckedDecimals(code currency.Code) bool {
	if _, listed := currency.FromAlpha3(code.String()); !listed {
		return false
	}
	switch code {
	case 955, 956, 957, 958, // XBA, XBB, XBC, XBD: bond market units
		959, 961, 962, 964, // XAU, XAG, XPT, XPD: precious metals
		960, 965, 994, // XDR, XUA, XSU: units of account
		963, 999: // XTS: testing, XXX: no currency
		return false
	}

	return true
}

// exactMoney converts a balance decoded from a JSON number to minor
// units. Below 2^52 minor units adjacent float64 values are less
// than one minor unit apart, so the shortest decimal that reads back as
// major is the decimal the bank sent, as long as that had no more
// fraction digits than the currency allows; ParseMajor rejects one that
// had more.
func exactMoney(major float64, code currency.Code) (money.Money, error) {
	if !hasCheckedDecimals(code) {
		return money.Money{}, fmt.Errorf("%w: %d", ErrUnknownCurrency, int(code))
	}
	if math.IsNaN(major) || math.IsInf(major, 0) {
		return money.Money{}, fmt.Errorf("business: balance %v is not a number", major)
	}
	if math.Abs(major)*float64(code.MinorPerMajor()) >= 1<<52 {
		return money.Money{}, fmt.Errorf("%w: balance %v %s is past the range a float64 holds exactly",
			money.ErrOverflow, major, code)
	}
	m, err := money.ParseMajor(strconv.FormatFloat(major, 'f', -1, 64), code)
	if err != nil {
		return money.Money{}, fmt.Errorf("business: balance: %w", err)
	}

	return m, nil
}

// Contact is a row from the salary-contacts directory.
type Contact struct {
	ID             string       `json:"id"` // UUID
	LEClientID     int64        `json:"leClientID"`
	FullName       string       `json:"fullName"`
	INN            string       `json:"inn"`
	DocumentType   DocumentType `json:"documentType,omitempty"`
	DocumentNumber string       `json:"documentNumber,omitempty"`
	DocumentSeries string       `json:"documentSeries,omitempty"`
	IBAN           string       `json:"iban"`
	PAN            string       `json:"pan,omitempty"`
}

// ContactsPage is a paginated result of [Client.Contacts] / [Client.SearchContacts].
type ContactsPage struct {
	HasMore  bool     `json:"hasMore"`
	Contacts Contacts `json:"contacts"`
}

// CreateContactRequest is the body of POST /ext/v1/salary-contacts.
// Either INN or (DocumentType + DocumentNumber) identifies the person; see [Client.CreateContact].
type CreateContactRequest struct {
	FirstName      string       `json:"firstName,omitempty"`
	LastName       string       `json:"lastName,omitempty"`
	MiddleName     string       `json:"middleName,omitempty"`
	INN            string       `json:"inn,omitempty"`
	DocumentType   DocumentType `json:"documentType,omitempty"`
	DocumentNumber string       `json:"documentNumber,omitempty"`
	DocumentSeries string       `json:"documentSeries,omitempty"`
	IBAN           string       `json:"iban,omitempty"`
	PAN            string       `json:"pan,omitempty"`
}

// SalaryRecipient is one row in a salary registry. FullName is
// required by [Client.CreateSalaryRegistry] and optional in
// [Client.SubmitSalaryRegistryBatch].
//
// Identify the recipient either by INN or by the document fields, not by
// both. Per the spec a batch recipient that has both is stored with an
// error and is not paid, and [Client.SearchSalaryRegistryRecipients]
// finds it neither by the INN nor by the document.
// [Client.SubmitSalaryRegistryBatch] refuses both, and neither, with
// [ErrInvalidRequest] before any request is made. The spec has no such rule
// for [Client.CreateSalaryRegistry], which sends them.
type SalaryRecipient struct {
	FullName       string       `json:"fullName,omitempty"`
	INN            string       `json:"inn,omitempty"`
	DocumentType   DocumentType `json:"documentType,omitempty"`
	DocumentNumber string       `json:"documentNumber,omitempty"`
	DocumentSeries string       `json:"documentSeries,omitempty"`
	IBAN           string       `json:"iban"`
	// Amount is in minor units (kopecks for UAH), 1 to 10000000000. A
	// value outside that is [ErrInvalidRequest], with no request made.
	Amount int64 `json:"amount"`
	// AdditionalPurpose is appended to the registry's payment purpose
	// for this recipient as is, without a separator — start it with a
	// space if one is needed. Only registry types whose
	// [SalaryRegistryType.AdditionalPurposeAllowed] is true accept it;
	// otherwise the whole request is rejected with 400 and errorCode
	// [ErrCodeSalaryAdditionalPurposeNotSupported]. Allowed characters:
	// Latin, Cyrillic (including ґ, є, і, ї), digits, space, ASCII
	// punctuation and №. The full purpose including this text may not
	// exceed 420 characters; text with forbidden characters or too long
	// is flagged as an error for this recipient. The SDK checks neither:
	// the registry's own purpose is not known to it, and the spec reports
	// both per recipient, not as a rejected request.
	AdditionalPurpose string `json:"additionalPurpose,omitempty"`
}

// ErrCodeSalaryAdditionalPurposeNotSupported is the errorCode of the
// 400 that [Client.CreateSalaryRegistry] and
// [Client.SubmitSalaryRegistryBatch] return when at least one recipient
// carries AdditionalPurpose but the registry type does not allow it. Per
// the spec a batch refused this way is not saved. Compare it with
// [github.com/OlexiyOdarchuk/go-monobank-sdk/v2.APIError].ErrorCode.
const ErrCodeSalaryAdditionalPurposeNotSupported = "SALARY_ADDITIONAL_PURPOSE_NOT_SUPPORTED"

// Other errorCode values of the corp-api spec
// (https://corp-api.monobank.ua/client-specification.yaml). Like
// [ErrCodeSalaryAdditionalPurposeNotSupported], compare each with
// [github.com/OlexiyOdarchuk/go-monobank-sdk/v2.APIError].ErrorCode. The
// values are copied from the spec as printed.
const (
	// ErrCodeWebhookTokenUnauthorized is the errorCode of the 400 that
	// [Client.SaveWebhook] returns when the company's token endpoint
	// (TokenURL) answered 401 or 403. The previous settings stay in force.
	ErrCodeWebhookTokenUnauthorized = "WEBHOOK_TOKEN_UNAUTHORIZED"
	// ErrCodeWebhookTokenInvalidResponse is the errorCode of the 400 that
	// [Client.SaveWebhook] returns when the token endpoint answered 2xx
	// without an access_token. The previous settings stay in force.
	ErrCodeWebhookTokenInvalidResponse = "WEBHOOK_TOKEN_INVALID_RESPONSE"
	// ErrCodeWebhookTokenUnreachable is the errorCode of the 400 that
	// [Client.SaveWebhook] returns when the token endpoint was
	// unreachable, did not answer in time or returned another status.
	// The previous settings stay in force.
	ErrCodeWebhookTokenUnreachable = "WEBHOOK_TOKEN_UNREACHABLE"

	// ErrCodeRegistryIdentifierRequired is the errorCode of the 400 that
	// [Client.SearchSalaryRegistryRecipients] returns when the request has
	// neither a registry ID nor a registry reference.
	ErrCodeRegistryIdentifierRequired = "REGISTRY_IDENTIFIER_REQUIRED"
	// ErrCodeRecipientIdentifierRequired is the errorCode of the 400 that
	// [Client.SearchSalaryRegistryRecipients] returns when the request has
	// no tax ID, no document type and no document number.
	ErrCodeRecipientIdentifierRequired = "RECIPIENT_IDENTIFIER_REQUIRED"
	// ErrCodeIncorrectRecipientIdentifiers is the errorCode of the 400
	// that [Client.SearchSalaryRegistryRecipients] returns when the request
	// has a tax ID together with any document field.
	ErrCodeIncorrectRecipientIdentifiers = "INCORRECT_RECIPIENT_IDENTIFIERS"
	// ErrCodeIncompleteDocument is the errorCode of the 400 that
	// [Client.SearchSalaryRegistryRecipients] returns when the request has
	// a document number without a document type, or the reverse.
	ErrCodeIncompleteDocument = "INCOMPLETE_DOCUMENT"
	// ErrCodeRegistryNotFound is the errorCode of the 404 that
	// [Client.SearchSalaryRegistryRecipients] returns when the registry
	// does not exist, belongs to another company or is deleted.
	ErrCodeRegistryNotFound = "REGISTRY_NOT_FOUND"
	// ErrCodeRecipientNotFound is the errorCode of the 404 that
	// [Client.SearchSalaryRegistryRecipients] returns when the registry
	// has no recipient with the given data. A row whose tax ID or document
	// failed validation on upload is stored without it and cannot be
	// found by it.
	ErrCodeRecipientNotFound = "RECIPIENT_NOT_FOUND"
	// ErrCodeRegistryNotProcessed is the errorCode of the 409 that
	// [Client.SearchSalaryRegistryRecipients] returns when the registry
	// has not been handed over to the bank for processing yet.
	ErrCodeRegistryNotProcessed = "REGISTRY_NOT_PROCESSED"

	// ErrCodeValidationError is the errorCode of the 400 that
	// [Client.SaveWebhook] and [Client.SearchSalaryRegistryRecipients]
	// return when the bank finds a field of the request invalid. For the
	// recipient search the spec lists a registry ID that is not a UUID, a
	// tax ID that is not 10 digits and an unknown document type, and says
	// the error description names the field. For SaveWebhook it gives a
	// missing or empty field and a URL that does not use HTTPS as
	// examples; the SDK refuses those itself with [ErrInvalidWebhook],
	// before any request. Other services also use generic words like this
	// one as error codes, so read it together with the call that returned
	// it.
	ErrCodeValidationError = "VALIDATION_ERROR"
	// ErrCodeBadRequest is the errorCode of the 400 that
	// [Client.SaveWebhook] and [Client.SearchSalaryRegistryRecipients]
	// return when the request body is not valid JSON (the spec's error
	// description is "Invalid request body"). Other services also use
	// generic words like this one as error codes, so read it together with
	// the call that returned it.
	ErrCodeBadRequest = "BAD_REQUEST"
)

// CreateSalaryRegistryRequest is the body of POST /ext/v1/payments/salary/registries.
type CreateSalaryRegistryRequest struct {
	RegistryName       string           `json:"registryName"`
	SenderIBAN         string           `json:"senderIban"`
	SalaryRegistryType string           `json:"salaryRegistryType"`
	From               string           `json:"from"` // YYYY-MM-DD
	To                 string           `json:"to"`   // YYYY-MM-DD
	Recipients         SalaryRecipients `json:"recipients"`
}

// SalaryRegistryCreated is the response to POST /ext/v1/payments/salary/registries.
type SalaryRegistryCreated struct {
	ID              string `json:"id"`
	State           string `json:"state"`
	CreateTimestamp string `json:"createTimestamp"` // ISO-8601
}

// SubmitSalaryRegistryBatchRequest is the body of POST
// /ext/v2/payments/salary/registries. Every batch of one registry must
// repeat the first batch's RegistryName, SenderIBAN,
// SalaryRegistryType, From and To, or the batch is rejected.
type SubmitSalaryRegistryBatchRequest struct {
	// RegistryReference is chosen by the caller and must be unique
	// within the company; it ties consecutive batches to one registry.
	// One that is empty or only whitespace is [ErrEmptyRegistryReference],
	// with no request made.
	RegistryReference  string `json:"registryReference"`
	RegistryName       string `json:"registryName,omitempty"`
	SenderIBAN         string `json:"senderIban"`
	SalaryRegistryType string `json:"salaryRegistryType"`
	From               string `json:"from"` // YYYY-MM-DD
	To                 string `json:"to"`   // YYYY-MM-DD
	// Recipients holds 1 to [MaxSalaryBatchRecipients] rows.
	Recipients SalaryRecipients `json:"recipients"`
}

// MaxSalaryBatchRecipients is the most recipients one call to
// [Client.SubmitSalaryRegistryBatch] accepts. A registry as a whole
// holds up to 100 000, across all of its batches; the SDK keeps no state
// between calls and does not count them.
const MaxSalaryBatchRecipients = 1000

// SalaryRegistryBatchAccepted is the response to POST
// /ext/v2/payments/salary/registries.
type SalaryRegistryBatchAccepted struct {
	ID                string         `json:"id"`
	RegistryReference string         `json:"registryReference"`
	State             RegistryStatus `json:"state"`           // RegistryAPILoading or RegistryAdded
	CreateTimestamp   string         `json:"createTimestamp"` // ISO-8601
}

// SalaryRegistryType is one alias from /payments/salary/registries/types.
type SalaryRegistryType struct {
	Alias       string `json:"alias"`
	Description string `json:"description"`
	// AdditionalPurposeAllowed reports whether recipients of this type
	// may carry [SalaryRecipient.AdditionalPurpose]. The bank omits the
	// field when they may not.
	AdditionalPurposeAllowed bool `json:"additionalPurposeAllowed,omitempty"`
}

// RegistryStatus is the lifecycle state of a salary registry.
type RegistryStatus string

// Possible RegistryStatus values. The status endpoint documents SAVED,
// IN_PROGRESS, PREPARED, CHANGE_REQUIRED, FAILED and SUCCEEDED.
const (
	RegistrySaved          RegistryStatus = "SAVED"
	RegistryInProgress     RegistryStatus = "IN_PROGRESS"
	RegistryPrepared       RegistryStatus = "PREPARED"
	RegistryChangeRequired RegistryStatus = "CHANGE_REQUIRED"
	// RegistryFailed: the registry was declined; see
	// [SalaryRegistryStatus.DeclineReason].
	RegistryFailed RegistryStatus = "FAILED"
	// RegistrySucceeded: the registry's payments are done.
	RegistrySucceeded RegistryStatus = "SUCCEEDED"

	// Deprecated: the status endpoint now documents [RegistryFailed]
	// ("FAILED"). Kept for code that compares against the old value;
	// [RegistryStatus.Terminal] accepts both.
	RegistryFail RegistryStatus = "FAIL"
	// Deprecated: the status endpoint now documents
	// [RegistrySucceeded] ("SUCCEEDED"). Kept for code that compares
	// against the old value; [RegistryStatus.Terminal] accepts both.
	RegistryPaymentsDone RegistryStatus = "PAYMENTS_DONE"

	// RegistryAPILoading: batches are still being uploaded or
	// processed (see [Client.SubmitSalaryRegistryBatch]). The spec
	// lists it, with [RegistryAdded], only for the batch-upload
	// response's state, not for the status endpoint.
	RegistryAPILoading RegistryStatus = "API_LOADING"
	// RegistryAdded: a batch-uploaded registry is finalized.
	RegistryAdded RegistryStatus = "ADDED"
)

// Terminal reports whether s is a final registry status: failed or
// succeeded, under either the current or the deprecated spelling.
func (s RegistryStatus) Terminal() bool {
	return s == RegistryFailed || s == RegistrySucceeded ||
		s == RegistryFail || s == RegistryPaymentsDone
}

// Failed reports whether s is the declined status, under either the
// current ("FAILED") or the deprecated ("FAIL") spelling.
func (s RegistryStatus) Failed() bool {
	return s == RegistryFailed || s == RegistryFail
}

// SalaryRegistryStatus is the response to GET /ext/v1/payments/salary/registries/{id}/status.
type SalaryRegistryStatus struct {
	Status    RegistryStatus `json:"status"`
	UpdatedAt string         `json:"updatedAt"` // ISO-8601
	// DeclineReason explains a declined registry. Per the spec it is
	// returned only with [RegistryFailed].
	DeclineReason string `json:"declineReason,omitempty"`
}

// OperationStatus is the per-operation state reported by /ext/v1/statement.
type OperationStatus string

// Possible OperationStatus values.
const (
	OperationDone     OperationStatus = "DONE"
	OperationPending  OperationStatus = "PENDING"
	OperationDeclined OperationStatus = "DECLINED"
)

// StatementItem is one operation in an account's statement.
//
// Store operations by ID and update their Status: an operation keeps its ID
// and its Time when it goes from [OperationPending] to [OperationDone] or
// [OperationDeclined]. So a statement of only the new time does not show the
// change: read a period that had pending operations again.
//
// A reversal is an operation of its own with Reverse true, and the first
// operation does not change. When monobank made the reversal, its ID is that of
// the first operation with the suffix "-R"; one made by another bank comes as an
// incoming operation. Use Reverse and do not parse the ID.
//
// The source of this is monobank staff in the API developers' chat (December
// 2026); the spec does not say it.
type StatementItem struct {
	// ID is stable, and unique across all accounts of the company.
	ID                string `json:"id"`
	ExternalReference string `json:"externalReference,omitempty"`
	// Time is when the operation was created.
	Time epoch.Seconds `json:"time"`
	// CompletedTime is zero while the operation is pending.
	CompletedTime epoch.Seconds `json:"completedTime,omitempty"`
	Description   string        `json:"description"`
	Amount        money.Money   `json:"amount"`
	// CurrencyCode is the operation's currency as corp-api ships it in
	// the statement: a string. Unlike [bank.Account.Currency] or
	// [acquiring.InvoiceStatusResponse.Currency] (numeric on the wire),
	// this field is a string whose format monobank is inconsistent
	// about — observed as alpha-3 ("UAH") in the wild, documented as
	// the numeric code ("980") in the published spec. For a typed
	// value use [currency.Parse], which accepts both (UnmarshalJSON
	// does this automatically for Amount.Code).
	CurrencyCode  string `json:"currencyCode"`
	ReceiptID     string `json:"receiptId,omitempty"`
	CounterEdrpou string `json:"counterEdrpou,omitempty"`
	CounterIBAN   string `json:"counterIban,omitempty"`
	CounterName   string `json:"counterName,omitempty"`
	// Reverse is true for the operation that reverses another one.
	Reverse bool            `json:"reverse,omitempty"`
	Status  OperationStatus `json:"status"`
	// UltimateDebit is present on budget payments, where the party
	// the money is owed by differs from the account it came from.
	UltimateDebit *StatementUltimateDebit `json:"ultimateDebit,omitempty"`
}

// UnmarshalJSON attaches a currency.Code to Amount by resolving
// currencyCode, which corp-api ships either as an alpha-3 name ("UAH")
// or as the numeric code ("980"); [currency.Parse] handles both. For
// unrecognized currencies, a number outside 1 to 999 included, Code stays zero
// (Amount.Minor is still parsed correctly). currencyCode and counterEdrpou are
// strings in the spec; a JSON number is read as the text it is written with,
// since the spec's own example of counterEdrpou is a number. A null time or
// completedTime leaves the field zero, as an absent one does. So does a null or
// absent amount here; the calls that return statement rows report it as an
// error.
func (s *StatementItem) UnmarshalJSON(data []byte) error {
	item, _, err := decodeStatementItem(data)
	if err != nil {
		return err
	}
	*s = item

	return nil
}

// StatementDirection is the sort order passed to [Client.Statement].
// Either value returns operations inside [from, to]; only the order
// differs. The spec marks the parameter deprecated, defaults it to
// DOWN, and describes it as "UP - Спочатку повертати нові операції,
// DOWN - спочатку повертати старі операції" (UP: newest first, DOWN:
// oldest first). Whether the server still honors it has not been
// confirmed; TestIntegration_Statement_directionOrder records what it
// does. [Client.StatementAll] asks for DOWN and stops with
// [ErrStatementOrder] if a page is not oldest first.
type StatementDirection string

// Possible StatementDirection values.
const (
	StatementUp   StatementDirection = "UP"
	StatementDown StatementDirection = "DOWN"
)

// PaymentReceiver is the destination side of a payment.
//
// EDRPOU is required. A payment to a person without a tax number, by an identity
// document, cannot be prepared for now; the bank plans to add it (monobank staff,
// API developers' chat, December 2026).
type PaymentReceiver struct {
	IBAN   string `json:"iban"`
	EDRPOU string `json:"edrpou"`
	Name   string `json:"name"`
}

// UltimateDebit names the party the money is actually owed by, as
// opposed to the account holder sending it. monobank uses it only for
// budget payments (бюджетні платежі) and ignores it on any other
// payment.
//
// Both fields are mandatory once the struct is present: ID is the
// ЄДРПОУ, ІПН or identity-document number of that party, and Name
// their name (3–240 characters). The statement side reports the same
// party through [StatementUltimateDebit], which spells the code
// differently — hence two types rather than one.
type UltimateDebit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// StatementUltimateDebit is the actual payer as it comes back in a
// statement entry. It carries the same pair as [UltimateDebit] but
// names the code idCode, and both fields are optional here.
type StatementUltimateDebit struct {
	Name   string `json:"name,omitempty"`
	IDCode string `json:"idCode,omitempty"`
}

// PaymentRequest is the body of POST /ext/v1/payment/prepare.
type PaymentRequest struct {
	SenderIBAN string          `json:"senderIban"`
	Receiver   PaymentReceiver `json:"receiver"`
	// Destination is the purpose of the payment: 6 to 420 characters, not
	// only whitespace.
	Destination       string `json:"destination"`
	Amount            int64  `json:"amount"`   // minor units
	Currency          string `json:"currency"` // "980", the only one the spec allows
	PayCode           string `json:"payCode,omitempty"`
	AdditionalInfo    string `json:"additionalInfo,omitempty"`
	ExternalReference string `json:"externalReference,omitempty"`
	// UltimateDebit is required for budget payments and ignored for
	// every other kind. A pointer so that an unset value stays out of
	// the payload — the bank requires both of its fields whenever the
	// object is present.
	UltimateDebit *UltimateDebit `json:"ultimateDebit,omitempty"`
}

// PaymentPrepared is the response to POST /ext/v1/payment/prepare.
type PaymentPrepared struct {
	ID string `json:"id"`
}

// PaymentStateValue is the lifecycle state of a prepared payment.
type PaymentStateValue string

// Possible PaymentStateValue values.
const (
	PaymentDraft       PaymentStateValue = "DRAFT"
	PaymentDeclined    PaymentStateValue = "DECLINED"
	PaymentInStatement PaymentStateValue = "IN_STATEMENT"
)

// PaymentState is the response to GET /ext/v1/payment/{id}/state and
// GET /ext/v1/payment/state.
type PaymentState struct {
	ID    string            `json:"id"`
	State PaymentStateValue `json:"state"`
}

// BatchAttribute is one attribute (line item) on an employee's payslip.
type BatchAttribute struct {
	// AttributeName is at least 1 character; a name that is empty is
	// [ErrInvalidRequest], with no request made.
	AttributeName string `json:"attributeName"`
	Value         string `json:"value"`
	// SortOrder is 0 or more; the lower the number, the higher the line. A
	// negative value is [ErrInvalidRequest], with no request made.
	SortOrder       int    `json:"sortOrder"`
	AttributeSuffix string `json:"attributeSuffix,omitempty"`
}

// BatchEmployee is one employee in a payslip batch.
type BatchEmployee struct {
	// Identification is a tax id or a passport number, 1 to 50 characters
	// (not bytes), not blank. A value outside that is [ErrInvalidRequest],
	// with no request made.
	Identification string `json:"identification"`
	// Attributes holds at least 1 row; an employee without any is
	// [ErrInvalidRequest], with no request made.
	Attributes BatchAttributes `json:"attributes"`
}

// BatchPayslipRequest is the body of POST /ext/v1/payslips/batch.
// Employees holds 1 to 1000 rows and Period is YYYY-MM; see
// [Client.UploadPayslips] for the limits that are checked.
type BatchPayslipRequest struct {
	Period    string         `json:"period"` // YYYY-MM
	Employees BatchEmployees `json:"employees"`
}

// DeletePayslipsRequest is the body of DELETE /ext/v1/payslips/batch.
// Period is YYYY-MM and Identifications holds at least 1 entry, none of
// them empty or blank; see
// [Client.DeletePayslips].
type DeletePayslipsRequest struct {
	Period          string   `json:"period"` // YYYY-MM
	Identifications []string `json:"identifications"`
}

// BatchStats summarizes a single payslip upload batch.
type BatchStats struct {
	EmployeesInBatch int `json:"employeesInBatch"`
	SuccessInBatch   int `json:"successInBatch"`
	FailedInBatch    int `json:"failedInBatch"`
}

// OverallStats summarizes everything uploaded for a period.
type OverallStats struct {
	TotalEmployees        int `json:"totalEmployees"`
	TotalSuccessEmployees int `json:"totalSuccessEmployees"`
	TotalFailedEmployees  int `json:"totalFailedEmployees"`
}

// FailedEmployeeReason enumerates per-row failure causes.
type FailedEmployeeReason string

// Possible FailedEmployeeReason values.
const (
	ContactNotFound FailedEmployeeReason = "CONTACT_NOT_FOUND"
)

// FailedEmployee is one row that didn't make it into a payslip batch.
type FailedEmployee struct {
	Identification string               `json:"identification"`
	Reason         FailedEmployeeReason `json:"reason"`
}

// BatchPayslipResponse is the inner result of POST /ext/v1/payslips/batch.
// Mono wraps it in `{"result": ...}` on the wire; methods on Client unwrap it.
type BatchPayslipResponse struct {
	Period          string          `json:"period"`
	Status          string          `json:"status"` // always "LOADED"
	BatchStats      BatchStats      `json:"batchStats"`
	OverallStats    OverallStats    `json:"overallStats"`
	FailedEmployees FailedEmployees `json:"failedEmployees"`
	CreatedAt       string          `json:"createdAt"`
	UpdatedAt       string          `json:"updatedAt"`
}

// ImportStatus is the lifecycle state of a payslip import for a period.
type ImportStatus string

// Possible ImportStatus values.
const (
	ImportLoading ImportStatus = "LOADING"
	ImportLoaded  ImportStatus = "LOADED"
	ImportFailed  ImportStatus = "FAILED"
	ImportSent    ImportStatus = "SENT"
	ImportDeleted ImportStatus = "DELETED"
)

// ImportStatusResponse is the inner result of GET /ext/v1/payslip-imports/status.
type ImportStatusResponse struct {
	Period                string          `json:"period"`
	Status                ImportStatus    `json:"status"`
	TotalEmployees        int             `json:"totalEmployees"`
	TotalSuccessEmployees int             `json:"totalSuccessEmployees"`
	TotalFailedEmployees  int             `json:"totalFailedEmployees"`
	FailedEmployees       FailedEmployees `json:"failedEmployees"`
	CreatedAt             string          `json:"createdAt"`
	UpdatedAt             string          `json:"updatedAt"`
}

// SendResult is the inner result of POST /ext/v1/payslip-imports/send.
type SendResult struct {
	Period        string `json:"period"`
	Status        string `json:"status"` // always "SENT"
	EmployeesSent int    `json:"employeesSent"`
}
