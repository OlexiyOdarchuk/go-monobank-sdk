package openbanking

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// The types of this file read a statement: an odd field of one row must not
// cost the caller the rest of the page. They are private because an
// UnmarshalJSON on an exported type would also apply where it stands in
// another answer, and in a caller's struct that embeds it.

// statementWire is the JSON of a [TransactionsResponse].
type statementWire struct {
	Account      accountWire `json:"account"`
	Transactions *reportWire `json:"transactions"`
}

func (w statementWire) page() *TransactionsResponse {
	page := &TransactionsResponse{Account: AccountReference{
		IBAN: string(w.Account.IBAN), Currency: string(w.Account.Currency), Product: string(w.Account.Product),
	}}
	if w.Transactions == nil {
		return page
	}
	page.Transactions = w.Transactions.report()

	return page
}

func (w *statementWire) model() any { return w.page() }

// lacks reports the entries that are not in the page. Only what is no object is
// left out: a field of the wrong form leaves the entry, see [Transaction].
func (w *statementWire) lacks() (string, error) {
	if w.Transactions == nil {
		return "", nil
	}
	var lost unreadable
	for _, list := range []struct {
		path string
		lost []rowerr.Lost
	}{{"transactions.booked", w.Transactions.Booked.Lost}, {"transactions.pending", w.Transactions.Pending.Lost}} {
		for _, l := range list.lost {
			lost.add(l.Index, fmt.Sprintf("%s[%d]", list.path, l.Index), "", " is not an object")
		}
	}

	return lost.path, lost.err()
}

// LogValue and Format mask the page as [TransactionsResponse] does.
func (w statementWire) LogValue() slog.Value { return w.page().LogValue() }

func (w statementWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

type accountWire struct {
	IBAN     lenient.Text `json:"iban"`
	Currency lenient.Text `json:"currency"`
	Product  lenient.Text `json:"product"`
}

type reportWire struct {
	Booked  rowerr.List[Transaction] `json:"booked"`
	Pending rowerr.List[Transaction] `json:"pending"`
	Links   lenientObject[linksWire] `json:"_links"`
}

func (w reportWire) report() *AccountReport {
	report := &AccountReport{Booked: w.Booked.Rows, Pending: w.Pending.Rows}
	if links := w.Links.value; links != nil {
		report.Links = AccountReportLinks{First: links.First.href(), Next: links.Next.href()}
	}

	return report
}

// LogValue and Format mask the rows as [AccountReport] does.
func (w reportWire) LogValue() slog.Value { return w.report().LogValue() }

func (w reportWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

type linksWire struct {
	First lenientLink `json:"first"`
	Next  lenientLink `json:"next"`
}

// lenientLink is the address of a link, empty when there is none.
type lenientLink string

// UnmarshalJSON never fails. A text in place of the object is the address.
func (l *lenientLink) UnmarshalJSON(data []byte) error {
	var link struct {
		Href lenient.Text `json:"href"`
	}
	if json.Unmarshal(data, &link) != nil {
		_ = json.Unmarshal(data, &link.Href)
	}
	*l = lenientLink(link.Href)

	return nil
}

func (l lenientLink) href() *Href {
	if isBlank(string(l)) {
		return nil
	}

	return &Href{Href: string(l)}
}

// transactionWire is the JSON of a [Transaction].
type transactionWire struct {
	TransactionID     lenient.Text                          `json:"transactionId"`
	BookingDate       lenientDate                           `json:"bookingDate"`
	TransactionAmount lenientObject[amountWire]             `json:"transactionAmount"`
	Creditor          lenientParty                          `json:"creditor"`
	Debtor            lenientParty                          `json:"debtor"`
	CardTransaction   lenientObject[CardTransactionDetails] `json:"cardTransaction"`
	Remittance        lenientTexts                          `json:"remittanceInformationUnstructured"`
}

type amountWire struct {
	Currency lenient.Text `json:"currency"`
	Value    lenient.Text `json:"amount"`
}

type partyWire struct {
	Name lenient.Text `json:"name"`
}

type lenientParty struct{ lenientObject[partyWire] }

func partyToWire(p *Party) (w lenientParty) {
	if p != nil {
		w.value = &partyWire{lenient.Text(p.Name)}
	}

	return w
}

func (w lenientParty) party() *Party {
	if w.value == nil {
		return nil
	}

	return &Party{Name: string(w.value.Name)}
}

// lenientObject is an object of an answer; value is nil when there is none.
type lenientObject[T any] struct {
	value *T
	// odd says that what came is neither null nor a T.
	odd bool
}

// UnmarshalJSON never fails: what is not an object leaves no value.
func (o *lenientObject[T]) UnmarshalJSON(data []byte) error {
	var v T
	if o.value != nil {
		v = *o.value
	}
	o.value, o.odd = nil, false
	switch {
	case string(data) == "null":
	case json.Unmarshal(data, &v) == nil:
		o.value = &v
	default:
		o.odd = true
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
