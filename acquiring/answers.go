package acquiring

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

// This file reads the 200 answers of the bank. The rule, shared with
// monobank-rs: an answer to a write needs its id and status, a money row
// needs its id, status, amount and currency, where the spec lists them;
// any other field may be absent or unreadable and is then left empty.
//
// The rule lives in the calls and not in an UnmarshalJSON of the exported
// types: callers and the webhook handler decode those too, and a method
// added to a type is promoted into the structs that embed it.

// Names of the fields that the calls cannot do without.
const (
	fieldInvoiceID      = "invoiceId"
	fieldSubscriptionID = "subscriptionId"
	fieldPageURL        = "pageUrl"
	fieldStatus         = "status"
	fieldAmount         = "amount"
	fieldCurrency       = "ccy"
	fieldList           = "list"
	fieldCancelList     = "cancelList"
)

// answerError says what is wrong with a 200 answer. A field that cannot be
// read is only named: the error of encoding/json, which may quote its
// value, is in causes.
type answerError struct {
	text   string
	causes []error
}

func (e *answerError) Error() string   { return e.text }
func (e *answerError) Unwrap() []error { return e.causes }

// incomplete is the error of an answer that lacks something. The body is
// not empty, but it is as useless as one, so it matches the same sentinel.
func incomplete(what string) error {
	return &answerError{text: "acquiring: " + what, causes: []error{monobank.ErrEmptyResponse}}
}

// undecodable is the error of a body that is not the JSON it should be.
func undecodable(err error) error {
	return &answerError{text: "decode response: " + err.Error(), causes: []error{err}}
}

// mayBeDone adds to err, of an answer to a write, that the write may have
// taken effect: the bank did answer 200. id is that of the operation if it
// is known.
func mayBeDone(id string, err error) error {
	if id != "" {
		id = " (" + banktext.Line(id) + ")"
	}

	return withNote(err, "the operation"+id+" may have been done")
}

func withNote(err error, note string) error {
	if err == nil {
		return nil
	}

	return &answerError{
		text:   "acquiring: " + strings.TrimPrefix(err.Error(), "acquiring: ") + "; " + note,
		causes: []error{err},
	}
}

// object is a JSON object of an answer with its fields not decoded yet.
type object map[string]json.RawMessage

// send sends req and returns the body of the 200. The errors are those of
// the client, unchanged.
func (c *Client) send(req *http.Request) ([]byte, error) {
	var body []byte
	if err := c.c.Do(req, &body, http.StatusOK); err != nil {
		return nil, err
	}

	return body, nil
}

// fetch sends req and returns the object the bank answered with.
func (c *Client) fetch(req *http.Request) (object, error) {
	body, err := c.send(req)
	if err != nil {
		return nil, err
	}

	return parseAnswer(body)
}

// parseAnswer reads body as one JSON object with nothing after it.
func parseAnswer(body []byte) (object, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, undecodable(monobank.ErrEmptyResponse)
	}
	var o object
	if err := json.Unmarshal(body, &o); err != nil {
		return nil, undecodable(err)
	}
	if o == nil {
		return nil, incomplete("the answer is null")
	}

	return o, nil
}

// field returns the value of name, nil if it is absent or null. Like
// encoding/json, it prefers the exact name and accepts any letter case.
func (o object) field(name string) json.RawMessage {
	raw, ok := o[name]
	if !ok {
		for k, v := range o {
			if strings.EqualFold(k, name) {
				raw = v

				break
			}
		}
	}
	if string(raw) == "null" {
		return nil
	}

	return raw
}

// has reports whether name is there, null included.
func (o object) has(name string) bool {
	for k := range o {
		if strings.EqualFold(k, name) {
			return true
		}
	}

	return false
}

// drop removes name in any letter case.
func (o object) drop(name string) {
	for k := range o {
		if strings.EqualFold(k, name) {
			delete(o, k)
		}
	}
}

// text returns a string or a number as text, "" for anything else.
func (o object) text(name string) string {
	var t lenient.Text
	if raw := o.field(name); raw != nil {
		_ = t.UnmarshalJSON(raw)
	}

	return string(t)
}

// blank reports whether raw is a string of nothing or of spaces.
func blank(raw json.RawMessage) bool {
	var s string

	return len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) == ""
}

// decode reads o into a T. A field that cannot be read is left empty and
// returned in bad with the reason.
func decode[T any](o object) (out T, bad map[string]error) {
	if unmarshalObject(o, &out) == nil {
		return out, nil
	}
	bad = map[string]error{}
	good := make(object, len(o))
	for name, raw := range o {
		var alone T
		if err := unmarshalObject(object{name: raw}, &alone); err != nil {
			bad[name] = err
		} else {
			good[name] = raw
		}
	}
	// A failed attempt may have filled a part of out.
	var clean T
	_ = unmarshalObject(good, &clean)

	return clean, bad
}

func unmarshalObject(o object, out any) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, out)
}

// unreadable returns an error for the first of names that is in bad.
func unreadable(bad map[string]error, names ...string) error {
	for _, name := range names {
		for k, err := range bad {
			if strings.EqualFold(k, name) {
				return &answerError{text: "acquiring: the answer has a " + name + " that cannot be read", causes: []error{err}}
			}
		}
	}

	return nil
}

// need returns an error for the first of names that is absent, null, blank
// or in bad. The currency also has to be a possible code: an int32 in the
// spec, and no code of ISO 4217 is below 1.
func (o object) need(bad map[string]error, names ...string) error {
	for _, name := range names {
		if err := unreadable(bad, name); err != nil {
			return err
		}
		raw := o.field(name)
		if raw == nil || blank(raw) {
			return o.lacks(name)
		}
		if name == fieldCurrency {
			if err := checkCurrency(raw); err != nil {
				return err
			}
		}
	}

	return nil
}

func checkCurrency(raw json.RawMessage) error {
	var c wireCurrency
	if err := c.UnmarshalJSON(raw); err != nil || c < 1 || c > math.MaxInt32 {
		return &answerError{text: "acquiring: the answer has a ccy that is not a currency code"}
	}

	return nil
}

// lacks is the error of an answer without name. The bank's errCode, if
// there is one, tells why.
func (o object) lacks(name string) error {
	what := "the answer has no " + name
	if code := o.text("errCode"); code != "" {
		what += ", but errCode " + banktext.Escape(banktext.Code(code))
	}

	return incomplete(what)
}

// needAny returns an error if none of names has a value that can be read.
// It is for the answers of which the spec requires no field at all.
func (o object) needAny(bad map[string]error, names ...string) error {
	for _, name := range names {
		if raw := o.field(name); raw != nil && !blank(raw) && unreadable(bad, name) == nil {
			return nil
		}
	}

	return o.lacks(names[0])
}

// readWrite sends a write once and reads its answer into out, of which it
// needs the fields named. id is the id of the operation if the request had one. If
// the answer cannot be used, the error says that the operation may have
// been done, and what could be read comes with it.
func readWrite[T any](c *Client, req *http.Request, out *T, id string, needs ...string) (*T, error) {
	body, err := c.send(req)
	if err != nil {
		return nil, err
	}
	o, err := parseAnswer(body)
	if err != nil {
		return nil, mayBeDone(id, err)
	}
	got, bad := decode[T](o)
	*out = got
	if id == "" {
		id = o.text(fieldInvoiceID)
	}
	if id == "" {
		id = o.text(fieldSubscriptionID)
	}

	return out, mayBeDone(id, o.need(bad, needs...))
}

// readObject sends a read and reads its answer into out, of which it needs
// the fields named.
func readObject[T any](c *Client, req *http.Request, out *T, needs ...string) (*T, error) {
	o, err := c.fetch(req)
	if err != nil {
		return nil, err
	}
	got, bad := decode[T](o)
	if err := o.need(bad, needs...); err != nil {
		return nil, err
	}
	*out = got

	return out, nil
}

// list returns the elements of the list name. A list that the spec does
// not require may be absent; null is an empty one, as the spec says of the
// T2P terminals. But an errCode in place of the list is not "no rows".
func (o object) list(name string, required bool) ([]json.RawMessage, error) {
	raw := o.field(name)
	if raw == nil {
		if o.text("errCode") != "" || (required && !o.has(name)) {
			return nil, o.lacks(name)
		}

		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, &answerError{text: "acquiring: the answer has a " + name + " that is not a list", causes: []error{err}}
	}

	return rows, nil
}

// readList sends a read and reads the list name of its answer into out, a
// pointer to a slice. One row of a wrong type fails the call; [readRows] is
// for the lists of money.
func (c *Client) readList(req *http.Request, out any, name string, required bool) error {
	o, err := c.fetch(req)
	if err != nil {
		return err
	}
	if _, err := o.list(name, required); err != nil {
		return err
	}
	raw := o.field(name)
	if raw == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return undecodable(err)
	}

	return nil
}

// maxNamedRows bounds the text of the error of [readRows].
const maxNamedRows = 3

// readRows reads the rows of the list name one by one. The rows that read
// says are unusable are left out and named in the error, by position and by
// the field idName: one bad row must neither pass for an empty one nor hide
// the others.
func readRows[T any](name, idName string, rows []json.RawMessage, read func(object) (T, error)) ([]T, error) {
	if rows == nil {
		return nil, nil
	}
	out := make([]T, 0, len(rows))
	var named []string
	var causes []error
	bad := 0
	for i, raw := range rows {
		var o object
		var row T
		err := json.Unmarshal(raw, &o)
		switch {
		case err != nil:
			err = &answerError{text: "not an object", causes: []error{err}}
		case o == nil:
			err = incomplete("null")
		default:
			row, err = read(o)
		}
		if err == nil {
			out = append(out, row)

			continue
		}
		bad++
		if bad > maxNamedRows {
			continue
		}
		at := fmt.Sprintf("%s[%d]", name, i)
		if id := o.text(idName); id != "" {
			at += " (" + idName + " " + banktext.Line(id) + ")"
		}
		named = append(named, at+": "+strings.TrimPrefix(err.Error(), "acquiring: "))
		causes = append(causes, err)
	}
	if bad == 0 {
		return out, nil
	}
	text := fmt.Sprintf("acquiring: %d of %d rows cannot be used: %s", bad, len(rows), strings.Join(named, "; "))
	if bad > maxNamedRows {
		text += "; and others"
	}

	return out, &answerError{text: text, causes: causes}
}

// readInvoice reads the state of an invoice. An entry of cancelList
// that cannot be used gives an error next to the state, since without the
// entry a refund would go unseen.
func readInvoice(o object) (*InvoiceStatusResponse, error) {
	refunds, refundsErr := readRefunds(o, "extRef", readCancelOp)
	o.drop(fieldCancelList)
	out, bad := decode[InvoiceStatusResponse](o)
	out.CancelList = refunds
	if err := o.need(bad, fieldInvoiceID, fieldStatus, fieldAmount, fieldCurrency); err != nil {
		return &out, err
	}

	return &out, refundsErr
}

// readRefunds reads the cancelList of an invoice or of a statement row; an
// invoice without refunds has none.
func readRefunds[T any](o object, idName string, read func(object) (T, error)) ([]T, error) {
	if o.field(fieldCancelList) == nil {
		return nil, nil
	}
	entries, err := o.list(fieldCancelList, false)
	if err != nil {
		return nil, err
	}

	return readRows(fieldCancelList, idName, entries, read)
}

// readCancelOp needs the status. The spec does not require the amount and
// the currency of an entry; when they are there, they have to be readable.
func readCancelOp(o object) (CancelOp, error) {
	out, bad := decode[CancelOp](o)
	if err := o.need(bad, fieldStatus); err != nil {
		return out, err
	}
	if err := unreadable(bad, fieldAmount, fieldCurrency); err != nil {
		return out, err
	}
	if raw := o.field(fieldCurrency); raw != nil {
		return out, checkCurrency(raw)
	}

	return out, nil
}

// readStatementRow needs the money of the row and of each of its refunds.
func readStatementRow(o object) (StatementInvoice, error) {
	refunds, err := readRefunds(o, "rrn", readStatementRefund)
	if err != nil {
		return StatementInvoice{}, err
	}
	o.drop(fieldCancelList)
	out, bad := decode[StatementInvoice](o)
	out.CancelList = refunds
	if err := o.need(bad, fieldInvoiceID, fieldStatus, fieldAmount, fieldCurrency); err != nil {
		return out, err
	}

	return out, unreadable(bad, "splitReceiverList")
}

func readStatementRefund(o object) (StatementRefund, error) {
	out, bad := decode[StatementRefund](o)

	return out, o.need(bad, fieldAmount, fieldCurrency)
}

func readSubscriptionPayment(o object) (SubscriptionPayment, error) {
	out, bad := decode[wireSubscriptionPayment](o)
	out.SubscriptionPayment.Currency = currency.Code(out.Currency)

	return out.SubscriptionPayment, o.need(bad, fieldStatus, fieldAmount, fieldCurrency)
}

// readSubscriptionListItem does not need a currency: the spec has no ccy in
// these rows.
func readSubscriptionListItem(o object) (SubscriptionListItem, error) {
	out, bad := decode[SubscriptionListItem](o)

	return out, o.need(bad, fieldSubscriptionID, fieldStatus, fieldAmount)
}

// errNoPageCount ends a walk over pages whose rows came without the number
// of pages: whether there are more is then unknown.
func errNoPageCount() error {
	return incomplete("the answer has rows but no totalPages, so there may be more")
}

// wireCurrency reads a currency code sent as a number or as text, "980" or
// "UAH". The spec types it as a number everywhere but in the T2P status.
type wireCurrency currency.Code

// UnmarshalJSON implements [json.Unmarshaler]. null leaves the code as it
// was, as it does for a plain number.
func (c *wireCurrency) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		return json.Unmarshal(data, (*currency.Code)(c))
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	code, ok := currency.Parse(s)
	if !ok {
		return errors.New("acquiring: ccy is not a currency code")
	}
	*c = wireCurrency(code)

	return nil
}

// The types below read, where the exported type has no UnmarshalJSON of
// its own, a number in place of text and a currency in place of a number.
// The shallower field wins in encoding/json.
type (
	wirePaymentInfo struct {
		PaymentInfo
		ApprovalCode lenient.Text `json:"approvalCode"`
		RRN          lenient.Text `json:"rrn"`
		TranID       lenient.Text `json:"tranId"`
		Terminal     lenient.Text `json:"terminal"`
		Country      lenient.Text `json:"country"`
	}
	wirePOSCancel struct {
		Status string       `json:"status"`
		TranID lenient.Text `json:"tranId"`
	}
	wirePOSStatus struct {
		POSTransactionCancelStatusResponse
		CancelRef      lenient.Text `json:"cancelRef"`
		OriginalTranID lenient.Text `json:"originalTranId"`
		RRN            lenient.Text `json:"rrn"`
	}
	wireWalletCard struct {
		WalletCard
		Country lenient.Text `json:"country"`
	}
	wireSubscription struct {
		SubscriptionStatusResponse
		Currency wireCurrency `json:"ccy"`
	}
	wireSubscriptionPayment struct {
		SubscriptionPayment
		Currency wireCurrency `json:"ccy"`
	}
)

func (p *wirePaymentInfo) info() *PaymentInfo {
	if p == nil {
		return nil
	}
	p.PaymentInfo.ApprovalCode = string(p.ApprovalCode)
	p.PaymentInfo.RRN = string(p.RRN)
	p.PaymentInfo.TranID = string(p.TranID)
	p.PaymentInfo.Terminal = string(p.Terminal)
	p.PaymentInfo.Country = string(p.Country)

	return &p.PaymentInfo
}
