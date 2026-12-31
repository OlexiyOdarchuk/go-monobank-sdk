package openbanking

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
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
func (w *startAuthorisationWire) lacks() (string, error) {
	const field = "_links.scaRedirect.href"
	if links := w.Links.value; links != nil && links.SCARedirect.came && links.SCARedirect.href() == nil {
		return field, noField(field)
	}

	return "", nil
}

// LogValue and Format mask the answer as [StartAuthorisationResponse] does.
func (w startAuthorisationWire) LogValue() slog.Value { return w.response().LogValue() }

func (w startAuthorisationWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// unreadable collects the rows, and the fields of rows, that were left out.
type unreadable struct {
	path  string // of the first one
	texts []string
}

func (u *unreadable) add(row, field, text string) {
	if u.path == "" {
		u.path = row + field
	}
	u.texts = append(u.texts, row+text)
}

// maxNamedRows limits the text of the error.
const maxNamedRows = 3

func (u *unreadable) err() error {
	switch n := len(u.texts); {
	case n == 0:
		return nil
	case n > maxNamedRows:
		return fmt.Errorf("%w: %s; and %d more", ErrUnreadableRow, strings.Join(u.texts[:maxNamedRows], "; "), n-maxNamedRows)
	default:
		return fmt.Errorf("%w: %s", ErrUnreadableRow, strings.Join(u.texts, "; "))
	}
}

type accountsWire struct {
	Accounts []lenientObject[struct {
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
		case r.value == nil:
			lost.add(row, "", " is not an object")

			continue
		case isBlank(string(r.value.ResourceID)):
			lost.add(row, ".resourceId", " has no resourceId")

			continue
		case r.value.Balances.odd:
			lost.add(row, ".balances", ".balances is not a list")
		}
		account := AccountDetails{
			ResourceID: string(r.value.ResourceID), IBAN: string(r.value.IBAN),
			Currency: string(r.value.Currency), Product: string(r.value.Product),
		}
		if rows := r.value.Balances.value; rows != nil {
			account.Balances = readBalances(row+".", *rows, &lost)
		}
		out.Accounts = append(out.Accounts, account)
	}

	return out, lost
}

func (w *accountsWire) model() any {
	out, _ := w.read()

	return out
}

func (w *accountsWire) lacks() (string, error) {
	_, lost := w.read()

	return lost.path, lost.err()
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

func (w *balancesWire) lacks() (string, error) {
	_, lost := w.read()

	return lost.path, lost.err()
}

type balanceRowWire = lenientObject[balanceWire]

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
		if r.value == nil {
			lost.add(row, "", " is not an object")

			continue
		}
		amount, credit := r.value.BalanceAmount.value, r.value.CreditLimitIncluded
		switch {
		case amount == nil:
			lost.add(row, ".balanceAmount", noAmount)
		case !currencyPattern.MatchString(string(amount.Currency)):
			lost.add(row, ".balanceAmount.currency", noAmount)
		case !amountPattern.MatchString(string(amount.Value)):
			lost.add(row, ".balanceAmount.amount", noAmount)
		case credit.odd: // without it the credit limit may pass for the customer's own money
			lost.add(row, ".creditLimitIncluded", " has no readable creditLimitIncluded")
		default:
			out = append(out, Balance{
				BalanceAmount:       Amount{Currency: string(amount.Currency), Value: string(amount.Value)},
				BalanceType:         BalanceType(r.value.BalanceType),
				CreditLimitIncluded: credit.value != nil && *credit.value,
			})
		}
	}

	return out
}
