// Package bank exposes the data types returned by the Open API
// (shared by the personal and corporate clients), plus the two
// unauthorized public endpoints: currency rates (/bank/currency) and
// the server key (/bank/sync).
//
// [Client] satisfies the webhook.KeyProvider interface, so the same
// instance can be used both for routine rate fetching and as a key
// source for the webhook handler:
//
//	keys := bank.New()
//	rates, err := keys.Rates(ctx)
//	if err != nil {
//		return err
//	}
//	h, err := webhook.NewHandler(ctx, webhook.Options{Keys: keys, ...})
//	if err != nil {
//		return err
//	}
//
// The handler calls [Client.ServerKey] on the first webhook that needs
// the key, or when you call its Warm method.
//
// [ClientInfo], [Account], [Jar] and [Transaction] are used
// identically by the personal and corporate clients (each one only
// adds its own authorization). Permissions determine which fields
// the bank includes. See
// [Account.HasBalance] and [ClientInfo.IsAdult].
package bank

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// MaxStatementWindow is the per-call statement window the SDK uses:
// 31 days. The spec allows slightly more — "31 доба + 1 година
// (2682000 секунд)" — so this leaves an hour of margin. monobank
// support (December 2026) said that limit is exact and does not depend
// on summer time. For wider ranges, use TransactionsRange on the
// personal/corporate clients — it automatically slices into windows of
// this size.
const MaxStatementWindow = 31 * 24 * time.Hour

// ClientInfo is the response of /personal/client-info: what the bank
// knows about the current client (name, accounts, jars, current
// webhook subscription).
type ClientInfo struct {
	ID         string `json:"clientId"`
	Name       string `json:"name"`
	WebHookURL string `json:"webHookUrl"`
	// Permissions is the set of granted permissions, one letter per
	// permission (for example "psfj"). The corporate spec defines the
	// letters, and auth.Permission lists them; the personal spec says
	// only that there is one letter per permission. Reflects what the
	// token actually carries.
	Permissions string   `json:"permissions,omitempty"`
	Accounts    Accounts `json:"accounts"`
	Jars        Jars     `json:"jars"`
	// ManagedClients lists the clients that granted this client (an
	// accountant) access to their FOP accounts. Absent for a token
	// without such access.
	//
	// Note: Mono does not deliver events for the FOP accounts shared
	// this way, so their state has to be read rather than awaited. The
	// spec does not say which read path covers them.
	ManagedClients ManagedClients `json:"managedClients,omitempty"`
	// IsAdult tells whether the client is 18 or older. Both the personal
	// and the corporate API send it only with the grant
	// auth.PermAdult ("A"). A nil pointer means the bank omitted the
	// field; it does not mean the client is a minor, and the corporate
	// spec says its absence tells nothing about the client's age. The
	// corporate spec also allows false when the date of birth is
	// unknown.
	IsAdult *bool `json:"isAdult,omitempty"`
}

// Account returns the client's account by id (shorthand for
// ClientInfo.Accounts.ByID).
func (c ClientInfo) Account(id string) (*Account, bool) {
	return c.Accounts.ByID(id)
}

// Jar returns the client's jar by id (shorthand for
// ClientInfo.Jars.ByID).
func (c ClientInfo) Jar(id string) (*Jar, bool) {
	return c.Jars.ByID(id)
}

// ManagedClient returns the managed client by its clientId (shorthand
// for ClientInfo.ManagedClients.ByID).
func (c ClientInfo) ManagedClient(id string) (*ManagedClient, bool) {
	return c.ManagedClients.ByID(id)
}

// LogValue implements [slog.LogValuer] so that logging a ClientInfo
// does not splash full name, IBANs and card masks into the log. Each
// sensitive field is replaced by a redacted summary (the first letter
// of the name, the origin of the URL, counts) — enough for debugging
// that the SDK fetched something, not enough to leak banking secrecy if
// the log winds up in a corporate log aggregator.
//
// Without this, slog at Debug level would render the raw struct,
// including every account's IBAN and every CardMask. Convert
// manually via the named fields if you really need the cleartext
// values in a controlled context.
func (c ClientInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("clientId", redact.Secret(c.ID)),
		slog.String("name", redact.Name(c.Name)),
		slog.String("webHookUrl", redact.URL(c.WebHookURL)),
		slog.Int("accounts", len(c.Accounts)),
		slog.Int("jars", len(c.Jars)),
		// Managed clients carry somebody else's name, TIN and IBANs —
		// the same reason Accounts/Jars are reduced to a count.
		slog.Int("managedClients", len(c.ManagedClients)),
	)
}

// Format prints, for every verb, the masked view that
// [ClientInfo.LogValue] gives slog.
func (c ClientInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// LogValue implements [slog.LogValuer] for a single ManagedClient.
// The struct is pure PII of a third party (name, РНОКПП, the IBANs of
// their FOP accounts); the clientId is masked like the other
// identifiers, and only the number of accounts stays readable.
func (m ManagedClient) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("clientId", redact.Secret(m.ID)),
		slog.String("name", redact.Name(m.Name)),
		slog.String("tin", redact.ID(m.TIN)),
		slog.Int("accounts", len(m.Accounts)),
	)
}

// Format prints, for every verb, the masked view that
// [ManagedClient.LogValue] gives slog.
func (m ManagedClient) Format(f fmt.State, verb rune) { redact.Format(f, verb, m.LogValue()) }

// LogValue implements [slog.LogValuer] for a single Account, hiding
// the account id, the IBAN and the card masks. The id is hidden as
// webhook.Data hides it. A zero Balance is logged only when
// [Account.HasBalance] is set, so an account from a response without
// balance does not read as an empty one.
func (a Account) LogValue() slog.Value {
	masks := make([]string, len(a.CardMasks))
	for i, m := range a.CardMasks {
		masks[i] = redact.CardMask(m)
	}
	attrs := []slog.Attr{
		slog.String("id", redact.Secret(a.AccountID)),
		slog.String("type", string(a.Type)),
		slog.String("currency", a.Currency.String()),
		slog.String("iban", redact.IBAN(a.IBAN)),
		slog.Any("cardMasks", masks),
	}
	// Not HasBalance alone: an Account built in code has it false too.
	if a.HasBalance || a.Balance.Minor != 0 {
		attrs = append(attrs, slog.String("balance", a.Balance.String()))
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked view that
// [Account.LogValue] gives slog.
func (a Account) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// Account is a single client bank account. Balance and CreditLimit
// are typed [money.Money]; on the wire Mono sends them as bare int64
// minor units with the currency in a separate currencyCode field.
// A custom UnmarshalJSON transparently attaches the [currency.Code]
// to the amounts.
//
// The corporate API sends balance and creditLimit only with the
// permissions "s" or "f"; with "S" or "F" alone it lists the accounts
// without them. A missing amount decodes as zero, so check HasBalance
// and HasCreditLimit before treating Balance or CreditLimit as data.
// The personal spec names no such condition.
type Account struct {
	AccountID    string        `json:"id"`
	SendID       string        `json:"sendId"`
	Balance      money.Money   `json:"balance"`
	CreditLimit  money.Money   `json:"creditLimit"`
	Currency     currency.Code `json:"currencyCode"`
	CashbackType CashbackType  `json:"cashbackType"`
	CardMasks    []string      `json:"maskedPan"` // masked card numbers
	Type         CardType      `json:"type"`
	IBAN         string        `json:"iban"`
	// HasBalance reports whether the response carried balance. Set by
	// UnmarshalJSON; not part of the wire format.
	//
	// HasBalance and HasCreditLimit do not survive a JSON round trip:
	// encoding an Account always writes "balance" and "creditLimit"
	// (0 when absent), so decoding it again sets both to true. An
	// account decoded from a response that carried the amounts has
	// them true, so comparing it with reflect.DeepEqual or
	// assert.Equal against an Account literal that does not set them
	// fails.
	HasBalance bool `json:"-"`
	// HasCreditLimit reports whether the response carried creditLimit.
	// Set by UnmarshalJSON; not part of the wire format. See
	// HasBalance for the JSON round trip and equality.
	HasCreditLimit bool `json:"-"`
}

// UnmarshalJSON decodes Account, records whether balance and
// creditLimit were present, and sets Code on the money-typed fields
// from the adjacent Currency.
func (a *Account) UnmarshalJSON(data []byte) error {
	type raw Account
	var r struct {
		raw
		// Shallower than raw's fields, so encoding/json fills these: a
		// nil pointer tells an absent (or null) amount from a zero one.
		Balance     *int64       `json:"balance"`
		CreditLimit *int64       `json:"creditLimit"`
		Currency    currencyCode `json:"currencyCode"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*a = Account(r.raw)
	a.Currency = currency.Code(r.Currency)
	if r.Balance != nil {
		a.Balance.Minor = *r.Balance
		a.HasBalance = true
	}
	if r.CreditLimit != nil {
		a.CreditLimit.Minor = *r.CreditLimit
		a.HasCreditLimit = true
	}
	a.Balance.Code = a.Currency
	a.CreditLimit.Code = a.Currency
	return nil
}

// Jar is a "jar" account (a savings goal). Balance and Goal use the
// typed [money.Money] (see the wire-format note on [Account]). Per the
// corporate spec goal is null when the jar has no goal; Goal is then
// zero, as it is when the field is absent.
type Jar struct {
	ID          string        `json:"id"`
	SendID      string        `json:"sendId"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Currency    currency.Code `json:"currencyCode"`
	Balance     money.Money   `json:"balance"`
	Goal        money.Money   `json:"goal"`
	// HasBalance reports whether the response carried balance: without it
	// Balance is zero, which is not an empty jar. Set by UnmarshalJSON; not
	// part of the wire format. See [Account.HasBalance] for the JSON round
	// trip and equality.
	HasBalance bool `json:"-"`
}

// UnmarshalJSON decodes Jar, records whether balance was present, and
// sets Code on the money-typed fields from the adjacent Currency.
func (j *Jar) UnmarshalJSON(data []byte) error {
	type raw Jar
	var r struct {
		raw
		// Shallower than raw.Balance; see [Account.UnmarshalJSON].
		Balance  *int64       `json:"balance"`
		Currency currencyCode `json:"currencyCode"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*j = Jar(r.raw)
	j.Currency = currency.Code(r.Currency)
	if r.Balance != nil {
		j.Balance.Minor = *r.Balance
		j.HasBalance = true
	}
	j.Balance.Code = j.Currency
	j.Goal.Code = j.Currency
	return nil
}

// ManagedClient is a client that shared their FOP accounts with the
// current client (an accountant). TIN is the РНОКПП (a personal
// taxpayer ID). The spec types tin as a string but its example is the
// unquoted number 1234567890, so a JSON number is accepted too and
// kept as written. A number cannot carry a leading zero; the SDK does
// not add one back.
//
// Accounts reuses [Account]: Mono sends a subset of the usual account
// fields here (no sendId or cashbackType), so those stay zero while the
// currency-aware decoding of the money fields is shared. maskedPan is
// an optional field in the corporate spec and is not in the personal
// one, so CardMasks may be empty. Events are not delivered for these
// accounts — see the note on [ClientInfo.ManagedClients].
type ManagedClient struct {
	ID       string   `json:"clientId"`
	TIN      string   `json:"tin"`
	Name     string   `json:"name"`
	Accounts Accounts `json:"accounts"`
}

// UnmarshalJSON decodes ManagedClient, reading tin from a JSON string
// or a JSON number (see [ManagedClient]).
func (m *ManagedClient) UnmarshalJSON(data []byte) error {
	type raw ManagedClient
	var r struct {
		raw
		// Shallower than raw.TIN, so encoding/json fills this one.
		TIN json.RawMessage `json:"tin"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	tin, err := textOrNumber(r.TIN)
	if err != nil {
		return fmt.Errorf("bank: managed client tin: %w", err)
	}
	*m = ManagedClient(r.raw)
	m.TIN = tin

	return nil
}

// textOrNumber reads a code that comes as a JSON string or as a number,
// which is kept as written. Absent and null are "".
func textOrNumber(data json.RawMessage) (string, error) {
	switch {
	case len(data) == 0 || string(data) == "null":
		return "", nil
	case data[0] == '"':
		var s string
		err := json.Unmarshal(data, &s)

		return s, err
	default:
		var n json.Number
		err := json.Unmarshal(data, &n)

		return n.String(), err
	}
}

// numericCode is an int32 that may also come as text ("980").
type numericCode int32

// UnmarshalJSON decodes the number. The error does not quote the text.
func (c *numericCode) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		return json.Unmarshal(data, (*int32)(c))
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return errors.New("bank: a numeric code is text that is not a number")
	}
	*c = numericCode(n)

	return nil
}

// currencyCode is a currency code that may come as a number, or as text with
// its digits or its letters. Not for [Transaction], which webhooks decode.
type currencyCode int32

func (c *currencyCode) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		return json.Unmarshal(data, (*int32)(c))
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	code, ok := currency.Parse(s)
	if !ok || code > math.MaxInt32 {
		return errors.New("bank: a currency code is text that is no code")
	}
	*c = currencyCode(code) //nolint:gosec // G115: checked above

	return nil
}

// ManagedClients is a slice of [ManagedClient].
type ManagedClients []ManagedClient

// ByID returns the managed client with the given clientId. ok=false
// when none matches. The pointer aliases the slice element.
func (ms ManagedClients) ByID(id string) (*ManagedClient, bool) {
	for i := range ms {
		if ms[i].ID == id {
			return &ms[i], true
		}
	}
	return nil, false
}

// listValue renders a list of n masked values as a group keyed by
// index ("0", "1", ...). slog has no list kind, and the JSON handler
// writes a []slog.Value as [{}], because slog.Value has no exported
// fields. Like any empty group, an empty list is left out of the record.
func listValue(n int, at func(i int) slog.Value) slog.Value {
	attrs := make([]slog.Attr, n)
	for i := range attrs {
		attrs[i] = slog.Attr{Key: strconv.Itoa(i), Value: at(i)}
	}

	return slog.GroupValue(attrs...)
}

// LogValue implements [slog.LogValuer] for the slice. Without it,
// slog.Any("clients", info.ManagedClients) renders the raw structs —
// [ManagedClient.LogValue] is never consulted for the elements, so a
// third party's name, РНОКПП and account IBANs land in the log
// verbatim. Delegating to the element keeps the redaction.
func (ms ManagedClients) LogValue() slog.Value {
	return listValue(len(ms), func(i int) slog.Value { return ms[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (ms ManagedClients) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, ms) }

// LogValue implements [slog.LogValuer]. A statement entry is the
// densest personal data the SDK handles: Description and Comment are
// free text that routinely names people and purposes, and the counter*
// fields identify the other side of the payment, so its name is hidden
// as a whole. Only the amounts and the transaction's own id stay
// readable — they are what makes a log entry useful without telling the
// reader who paid whom for what.
func (t Transaction) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", t.ID),
		slog.Time("time", t.Time.Time),
		slog.String("amount", t.Amount.String()),
		slog.String("currency", t.Currency.String()),
		slog.Int("mcc", int(t.MCC)),
		slog.Bool("hold", t.Hold),
		slog.Bool("descriptionSet", t.Description != ""),
		slog.Bool("commentSet", t.Comment != ""),
		slog.String("counterIban", redact.IBAN(t.IBAN)),
		slog.String("counterEdrpou", redact.ID(t.EDRPOU)),
		slog.String("counterName", redact.Secret(t.CounterName)),
	)
}

// Format prints, for every verb, the masked view that
// [Transaction.LogValue] gives slog.
func (t Transaction) Format(f fmt.State, verb rune) { redact.Format(f, verb, t.LogValue()) }

// LogValue implements [slog.LogValuer] for the slice — see
// [ManagedClients.LogValue] on why the element's method is not enough.
func (ts Transactions) LogValue() slog.Value {
	return listValue(len(ts), func(i int) slog.Value { return ts[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (ts Transactions) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, ts) }

// LogValue implements [slog.LogValuer]. A jar's title and description
// are user-written and often carry a name or a medical purpose, so
// they are reduced to their presence. The id is hidden like the
// account's: a statement is asked for with either. The balance is logged
// by the same rule as in [Account.LogValue].
func (j Jar) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("id", redact.Secret(j.ID)),
		slog.String("currency", j.Currency.String()),
	}
	if j.HasBalance || j.Balance.Minor != 0 {
		attrs = append(attrs, slog.String("balance", j.Balance.String()))
	}

	return slog.GroupValue(append(attrs,
		slog.String("goal", j.Goal.String()),
		slog.Bool("titleSet", j.Title != ""),
		slog.Bool("descriptionSet", j.Description != ""),
	)...)
}

// Format prints, for every verb, the masked view that
// [Jar.LogValue] gives slog.
func (j Jar) Format(f fmt.State, verb rune) { redact.Format(f, verb, j.LogValue()) }

// LogValue implements [slog.LogValuer] for the slice, for the same
// reason as [Transactions.LogValue].
func (js Jars) LogValue() slog.Value {
	return listValue(len(js), func(i int) slog.Value { return js[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (js Jars) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, js) }

// CardType is the visual / product type of a card tied to an account.
type CardType string

// Possible values of CardType. These are Mono product lines.
const (
	Black    CardType = "black"
	White    CardType = "white"
	Platinum CardType = "platinum"
	Iron     CardType = "iron"
	FOP      CardType = "fop" // FOP (card for sole proprietors)
	Yellow   CardType = "yellow"
	EAid     CardType = "eAid" // єПідтримка
	// Rebuilding is the єВідновлення card, which receives the state
	// compensation for damaged housing. It is in the account type enum
	// of the corporate spec; the personal spec's enum does not list it.
	// The spec does not describe the product: the description comes
	// from monobank's product pages (monobank.ua/rebuilding).
	Rebuilding CardType = "rebuilding"
	// ATB is the joint mono × ATB card. It is in the account type enum
	// of the corporate spec; the personal spec's enum does not list it.
	// The spec does not describe the product: the description comes
	// from monobank's product pages.
	ATB CardType = "atb"
	// MadeInUkraine is the card with cashback on goods made in Ukraine.
	// It is in the account type enum of the corporate spec; the
	// personal spec's enum does not list it. The spec does not describe
	// the product: the description comes from monobank's product pages.
	MadeInUkraine CardType = "madeInUkraine"
	// Diia is the Дія.Картка card. It is in the account type enum of
	// the corporate spec; the personal spec's enum does not list it.
	// The spec does not describe the product: the description comes
	// from monobank's product pages.
	Diia CardType = "diia"
)

// CashbackType is the cashback program an account accrues in. The
// spec's enum is None, UAH, Miles — an account without cashback
// reports [CashbackNone]; an empty value only means the field was
// absent.
type CashbackType string

// Possible values of CashbackType.
const (
	CashbackNone  CashbackType = "None"
	CashbackUAH   CashbackType = "UAH"   // hryvnia cashback
	CashbackMiles CashbackType = "Miles" // "mili" bonus miles
)

// Accounts is a slice of [Account].
type Accounts []Account

// ByID returns the account with the given id (the "black"/"fop" card
// id, not the IBAN). ok=false when no account matches. The pointer
// aliases the slice element, so mutating it mutates the slice.
func (as Accounts) ByID(id string) (*Account, bool) {
	for i := range as {
		if as[i].AccountID == id {
			return &as[i], true
		}
	}
	return nil, false
}

// LogValue implements [slog.LogValuer] for the slice, for the same
// reason as [ManagedClients.LogValue]: slog does not reach through a
// slice to the element's LogValuer, so logging Accounts directly
// would print every IBAN and card mask in full.
func (as Accounts) LogValue() slog.Value {
	return listValue(len(as), func(i int) slog.Value { return as[i].LogValue() })
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (as Accounts) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, as) }

// ByIBAN returns the account with the given IBAN. ok=false when no
// account matches.
func (as Accounts) ByIBAN(iban string) (*Account, bool) {
	for i := range as {
		if as[i].IBAN == iban {
			return &as[i], true
		}
	}
	return nil, false
}

// ByCurrency returns every account held in the given currency (a
// client may have several — for example a UAH black card and a UAH
// FOP account). The result is empty when none match.
func (as Accounts) ByCurrency(code currency.Code) Accounts {
	var out Accounts
	for i := range as {
		if as[i].Currency == code {
			out = append(out, as[i])
		}
	}
	return out
}

// Jars is a slice of [Jar].
type Jars []Jar

// ByID returns the jar with the given id. ok=false when none matches.
// The pointer aliases the slice element.
func (js Jars) ByID(id string) (*Jar, bool) {
	for i := range js {
		if js[i].ID == id {
			return &js[i], true
		}
	}
	return nil, false
}

// Transaction is one statement entry, as the personal and corporate
// statements and the personal webhook send it. The monetary fields are
// typed [money.Money] in minor units. The row names one currency,
// currencyCode, and it is the operation's currency, not the account's
// (checked live on 2026-12-16; the spec says "Код валюти рахунку").
// Amount and Balance are in the account's currency, which the row does
// not carry. On decoding:
//
//   - OperationAmount always gets Code from currencyCode.
//   - When amount equals operationAmount and is not zero, the operation
//     was in the account's currency, and Amount, Balance,
//     CashbackAmount and CommissionRate get the same Code, as in v2.3.x.
//   - Otherwise (the amounts differ, or both are zero) those four keep a
//     zero Code (unknown currency). Zero is excluded because a 0 USD
//     card check on a UAH card would otherwise tag the UAH balance USD.
//
// The rule has limits both ways. A foreign operation whose two amounts
// happen to coincide (1 euro cent from a USD account) is tagged with the
// operation's currency. An ordinary same-currency row is left untagged
// when its amounts are zero or differ (for example, by a commission),
// so a UAH statement can mix tagged and untagged rows. Code that sums
// tx.Amount into money.New(0, currency.UAH) then gets "money: cannot
// add UAH + 0" from [money.Money.Add] on such a row; Sub fails the same
// way, and Equal against a UAH value is false. Call
// [Transactions.SetAccountCurrency] (or [Transaction.SetAccountCurrency]
// for one row) with the [Account.Currency] of the account before
// working with Amount or Balance; it sets them in every case.
//
// Up to v2.3.x every money field got Code from currencyCode, so the
// account-currency amount of a cross-currency payment was tagged with
// the operation's currency. With a zero Code, [Rates.Convert] finds no
// rate and returns [ErrNoRate] rather than a wrong number, and String
// prints the code as "0".
type Transaction struct {
	ID          string        `json:"id"`
	Time        epoch.Seconds `json:"time"`
	Description string        `json:"description"`
	MCC         int32         `json:"mcc"`
	OriginalMCC int32         `json:"originalMcc"`
	Hold        bool          `json:"hold"`
	// Amount is the value in the account currency. See the note on
	// [Transaction] for when Code is set.
	Amount money.Money `json:"amount"`
	// OperationAmount is the value in the operation's currency,
	// Currency.
	OperationAmount money.Money `json:"operationAmount"`
	// Currency is the ISO 4217 numeric code from currencyCode: the
	// operation's currency, not the account's (see the note on
	// [Transaction]).
	Currency currency.Code `json:"currencyCode"`
	// CommissionRate is the commission in minor units. The spec does
	// not say in which currency; Code follows Amount on decoding, and
	// [Transaction.SetAccountCurrency] sets the account currency here,
	// which is an assumption.
	CommissionRate money.Money `json:"commissionRate"`
	// CashbackAmount is the cashback in minor units of the account's
	// cashback currency ([Account.CashbackType]: hryvnias or miles,
	// which have no ISO 4217 code). Code follows Amount on decoding, and
	// [Transaction.SetAccountCurrency] re-tags it only if decoding had
	// tagged it.
	CashbackAmount money.Money `json:"cashbackAmount"`
	// Balance is the account's balance after the operation, in the
	// account currency. Code follows Amount on decoding.
	Balance money.Money `json:"balance"`
	Comment string      `json:"comment"`
	// ReceiptID is the receipt number for check.gov.ua; the spec says
	// the field may be absent.
	ReceiptID string `json:"receiptId"`
	// InvoiceID is sent for operations that credit funds. The corporate
	// spec calls it the id of the acquiring invoice, present only for
	// credits to FOP accounts; the personal spec calls it the FOP
	// receipt number.
	InvoiceID string `json:"invoiceId"`
	// EDRPOU is the counterparty's ЄДРПОУ code. Per the personal spec it
	// is present for FOP accounts only; the corporate spec says it may be
	// absent and is usually present for FOP accounts. A JSON number is
	// accepted too and kept as written.
	EDRPOU string `json:"counterEdrpou"`
	// IBAN is the counterparty's IBAN. The specs say the same about its
	// presence as about EDRPOU.
	IBAN string `json:"counterIban"`
	// CounterName is the counterparty's name. The personal spec does not
	// restrict it to FOP accounts; the corporate spec describes it as it
	// does counterEdrpou and counterIban.
	CounterName string `json:"counterName"`
}

// UnmarshalJSON decodes Transaction and attaches Currency to the money
// fields by the rule in the note on [Transaction]. A null time leaves
// Time zero, as an absent one does; epoch.Seconds alone would fail on it.
// The numeric codes may also come as text, and counterEdrpou as a number.
//
// A row without id, time or amount decodes here; the statement calls of the
// clients refuse it.
func (t *Transaction) UnmarshalJSON(data []byte) error {
	type raw Transaction
	var r struct {
		raw
		// Shallower than raw.Time, so encoding/json fills this one: a
		// nil pointer tells a null time from a value, and null never
		// reaches epoch.Seconds, which fails on it.
		Time        *epoch.Seconds  `json:"time"`
		MCC         numericCode     `json:"mcc"`
		OriginalMCC numericCode     `json:"originalMcc"`
		Currency    numericCode     `json:"currencyCode"`
		EDRPOU      json.RawMessage `json:"counterEdrpou"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	edrpou, err := textOrNumber(r.EDRPOU)
	if err != nil {
		return fmt.Errorf("bank: counterEdrpou: %w", err)
	}
	*t = Transaction(r.raw)
	t.MCC, t.OriginalMCC = int32(r.MCC), int32(r.OriginalMCC)
	t.Currency, t.EDRPOU = currency.Code(r.Currency), edrpou
	if r.Time != nil {
		t.Time = *r.Time
	}
	c := t.Currency
	t.OperationAmount.Code = c
	if t.Amount.Minor == t.OperationAmount.Minor && t.Amount.Minor != 0 {
		t.Amount.Code = c
		t.CommissionRate.Code = c
		t.CashbackAmount.Code = c
		t.Balance.Code = c
	}

	return nil
}

// SetAccountCurrency sets Code on Amount, Balance and CommissionRate,
// the fields in the account currency, which the statement row does not
// carry, whether or not decoding tagged them. Pass the
// [Account.Currency] of the account the statement or webhook is for.
//
// CashbackAmount gets code only if it already has a Code, so that the
// operation's currency from decoding does not stay on it. An untagged
// one stays untagged: cashback may be in hryvnias on a foreign-currency
// account. To set the cashback currency yourself, call
// SetAccountCurrency first: it cannot tell a Code you set from one that
// decoding set, and replaces both. OperationAmount is left as it is.
//
// The Code does not survive a JSON round trip: the wire format has no
// account currency, so a Transaction encoded and decoded again is
// tagged by the decoding rule in [Transaction], and SetAccountCurrency
// has to be called again after decoding.
func (t *Transaction) SetAccountCurrency(code currency.Code) {
	t.Amount.Code = code
	t.Balance.Code = code
	t.CommissionRate.Code = code
	if t.CashbackAmount.Code != 0 {
		t.CashbackAmount.Code = code
	}
}

// Transactions is a slice of [Transaction].
type Transactions []Transaction

// SetAccountCurrency calls [Transaction.SetAccountCurrency] on every
// element, in place. A statement is for one account, so one currency
// fits all of its rows.
func (ts Transactions) SetAccountCurrency(code currency.Code) {
	for i := range ts {
		ts[i].SetAccountCurrency(code)
	}
}

// validMCC reports whether an int32 is a syntactically valid ISO
// 18245 MCC (1..9999). Negative numbers (a wire glitch on a signed
// int32) and zero are rejected — there is no MCC 0.
func validMCC(n int32) bool { return n >= 1 && n <= 9999 }

// MCCCode returns the typed MCC of the transaction. Handy for
// chaining .Category() to group spending. Values outside the valid
// range 1..9999 (a wire glitch or a future field expansion) are
// reported as Code(0), which Category() folds into
// [mcc.CategoryUnknown].
func (t Transaction) MCCCode() mcc.Code {
	if !validMCC(t.MCC) {
		return mcc.Code(0)
	}
	return mcc.Code(t.MCC)
}

// OriginalMCCCode returns the MCC before Mono remapped it (for
// example, for cashback logic). Same validity check as [MCCCode].
func (t Transaction) OriginalMCCCode() mcc.Code {
	if !validMCC(t.OriginalMCC) {
		return mcc.Code(0)
	}
	return mcc.Code(t.OriginalMCC)
}
