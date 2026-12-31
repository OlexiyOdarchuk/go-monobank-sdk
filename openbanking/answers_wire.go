package openbanking

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// The types of this file read the answers in which an odd field must not cost
// the caller the rest. They are private for the reason given in
// statement_wire.go.

// createdLink is a link in the answer to a call that creates something.
type createdLink struct {
	address string
	came    bool // it is there and not null, whatever it is
}

// UnmarshalJSON never fails. A text in place of the object is the address.
func (l *createdLink) UnmarshalJSON(data []byte) error {
	var (
		text string
		link struct {
			Href string `json:"href"`
		}
	)
	if json.Unmarshal(data, &text) != nil {
		_ = json.Unmarshal(data, &link)
		text = link.Href
	}
	*l = createdLink{address: text, came: string(data) != "null"}

	return nil
}

func (l createdLink) href() *Href { return lenientLink(l.address).href() }

type startLinkWire struct {
	StartAuthorisation createdLink `json:"startAuthorisation"`
}

type createConsentWire struct {
	CreateConsentResponse
	Links lenientObject[startLinkWire] `json:"_links"`
}

func (w *createConsentWire) response() *CreateConsentResponse {
	if w == nil {
		return nil
	}
	out := w.CreateConsentResponse
	if links := w.Links.value; links != nil {
		out.Links.StartAuthorisation = links.StartAuthorisation.href()
	}

	return &out
}

func (w *createConsentWire) model() any { return w.response() }

// LogValue and Format mask the answer as [CreateConsentResponse] does.
func (w createConsentWire) LogValue() slog.Value { return w.response().LogValue() }

func (w createConsentWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

type createPaymentWire struct {
	CreatePaymentResponse
	Links lenientObject[startLinkWire] `json:"_links"`
}

func (w *createPaymentWire) response() *CreatePaymentResponse {
	if w == nil {
		return nil
	}
	out := w.CreatePaymentResponse
	if links := w.Links.value; links != nil {
		out.Links.StartAuthorisation = links.StartAuthorisation.href()
	}

	return &out
}

func (w *createPaymentWire) model() any { return w.response() }

// LogValue and Format mask the answer as [CreatePaymentResponse] does.
func (w createPaymentWire) LogValue() slog.Value { return w.response().LogValue() }

func (w createPaymentWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

type startAuthorisationWire struct {
	StartAuthorisationResponse
	Links lenientObject[struct {
		SCARedirect createdLink `json:"scaRedirect"`
		SCAStatus   createdLink `json:"scaStatus"`
	}] `json:"_links"`
}

func (w *startAuthorisationWire) response() *StartAuthorisationResponse {
	if w == nil {
		return nil
	}
	out := w.StartAuthorisationResponse
	if links := w.Links.value; links != nil {
		out.Links = AuthorisationLinks{SCARedirect: links.SCARedirect.href(), SCAStatus: links.SCAStatus.href()}
	}

	return &out
}

func (w *startAuthorisationWire) model() any { return w.response() }

// lacks reports a scaRedirect without an address: the customer is to be sent
// there. The spec allows an answer without the link.
func (w *startAuthorisationWire) lacks() error {
	const field = "_links.scaRedirect.href"
	if links := w.Links.value; links != nil && links.SCARedirect.came && links.SCARedirect.href() == nil {
		return rowerr.At(noField(field), field, true)
	}

	return nil
}

// LogValue and Format mask the answer as [StartAuthorisationResponse] does.
func (w startAuthorisationWire) LogValue() slog.Value { return w.response().LogValue() }

func (w startAuthorisationWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// unreadable collects the rows, and the fields of rows, that were left out.
type unreadable struct {
	path    string // of the first one
	missing bool   // what is at path did not come
	rows    []*monobank.RowError
	// nested are the balances left out of the accounts of a list: an account
	// that lacks one is not whole, so the error is no RowError.
	nested []*monobank.RowError
	// more is for the first list that is lost as a whole, so that nothing tells
	// how many rows are missing.
	more error
}

// add takes the row at index i of its list, whose path is row.
// missing says that its field did not come.
func (u *unreadable) add(i int, row, field string, missing bool, text string) {
	if u.path == "" {
		u.path, u.missing = row+field, missing
	}
	u.rows = append(u.rows, &monobank.RowError{Index: i, Err: jsonfield.Unusable(fmt.Errorf("%w: %s%s", ErrUnreadableRow, row, text))})
}

// addRow takes a row that err says cannot be read as a whole.
func (u *unreadable) addRow(i int, row string, err error) {
	if errors.Is(err, rowerr.ErrNotObject) {
		u.add(i, row, "", false, " is not an object")

		return
	}
	u.rows = append(u.rows, &monobank.RowError{Index: i, Err: jsonfield.Unusable(fmt.Errorf("%w: %s: %w", ErrUnreadableRow, row, err))})
}

func (u *unreadable) err() error {
	join := func(rows []*monobank.RowError) error {
		return rowerr.JoinAt(rows, ErrUnreadableRow.Error()+": ", u.path, u.missing)
	}
	more := u.more
	if more != nil {
		more = rowerr.At(jsonfield.Unusable(more), u.path, u.missing)
	}

	return rowerr.End(join(u.rows), rowerr.End(rowerr.Nested(join(u.nested)), more))
}

type accountsWire struct {
	Accounts []rowerr.Row[struct {
		accountWire
		ResourceID lenient.Text                    `json:"resourceId"`
		Balances   lenientObject[[]balanceRowWire] `json:"balances"`
	}] `json:"accounts"`
}

func (w *accountsWire) read() (*AccountsResponse, unreadable) {
	var lost unreadable
	out := &AccountsResponse{Accounts: make(AccountList, 0, len(w.Accounts))}
	for i, r := range w.Accounts {
		row := fmt.Sprintf("accounts[%d]", i)
		switch {
		case r.Err != nil:
			lost.addRow(i, row, r.Err)

			continue
		case isBlank(string(r.Value.ResourceID)):
			lost.add(i, row, ".resourceId", true, " has no resourceId")

			continue
		case r.Value.Balances.odd:
			if lost.path == "" {
				lost.path = row + ".balances"
			}
			lost.more = cmp.Or(lost.more, fmt.Errorf("%w: %s.balances is not a list", ErrUnreadableRow, row))
		}
		account := AccountDetails{
			ResourceID: string(r.Value.ResourceID), IBAN: string(r.Value.IBAN),
			Currency: string(r.Value.Currency), Product: string(r.Value.Product),
		}
		if rows := r.Value.Balances.value; rows != nil {
			inner := unreadable{path: lost.path, missing: lost.missing}
			account.Balances = readBalances(row+".", *rows, &inner)
			lost.path, lost.missing = inner.path, inner.missing
			lost.nested = append(lost.nested, inner.rows...)
		}
		out.Accounts = append(out.Accounts, account)
	}

	return out, lost
}

func (w *accountsWire) model() any {
	out, _ := w.read()

	return out
}

func (w *accountsWire) lacks() error {
	_, lost := w.read()

	return lost.err()
}

type balancesWire struct {
	Account  lenientObject[accountWire] `json:"account"`
	Balances []balanceRowWire           `json:"balances"`
}

func (w *balancesWire) read() (*BalancesResponse, unreadable) {
	var lost unreadable
	out := &BalancesResponse{Balances: readBalances("", w.Balances, &lost)}
	if account := w.Account.value; account != nil {
		out.Account = AccountReference{
			IBAN: string(account.IBAN), Currency: string(account.Currency), Product: string(account.Product),
		}
	}

	return out, lost
}

func (w *balancesWire) model() any {
	out, _ := w.read()

	return out
}

func (w *balancesWire) lacks() error {
	_, lost := w.read()

	return lost.err()
}

type balanceRowWire = rowerr.Row[balanceWire]

type balanceWire struct {
	BalanceAmount       lenientObject[amountWire] `json:"balanceAmount"`
	BalanceType         lenient.Text              `json:"balanceType"`
	CreditLimitIncluded lenientObject[bool]       `json:"creditLimitIncluded"`
}

// readBalances returns the rows that can be read and adds the others to lost.
func readBalances(of string, rows []balanceRowWire, lost *unreadable) []Balance {
	const noAmount = " has no readable balanceAmount"
	out := make([]Balance, 0, len(rows))
	for i, r := range rows {
		row := fmt.Sprintf("%sbalances[%d]", of, i)
		if r.Err != nil {
			lost.addRow(i, row, r.Err)

			continue
		}
		amount, credit := r.Value.BalanceAmount.value, r.Value.CreditLimitIncluded
		switch {
		case amount == nil:
			lost.add(i, row, ".balanceAmount", !r.Value.BalanceAmount.odd, noAmount)
		case !currencyPattern.MatchString(string(amount.Currency)):
			lost.add(i, row, ".balanceAmount.currency", isBlank(string(amount.Currency)), noAmount)
		case !amountPattern.MatchString(string(amount.Value)):
			lost.add(i, row, ".balanceAmount.amount", isBlank(string(amount.Value)), noAmount)
		case credit.odd: // without it the credit limit may pass for the customer's own money
			lost.add(i, row, ".creditLimitIncluded", false, " has no readable creditLimitIncluded")
		default:
			out = append(out, Balance{
				BalanceAmount:       Amount{Currency: string(amount.Currency), Value: string(amount.Value)},
				BalanceType:         BalanceType(r.Value.BalanceType),
				CreditLimitIncluded: credit.value != nil && *credit.value,
			})
		}
	}

	return out
}
