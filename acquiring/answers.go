package acquiring

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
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
func mayBeDone(id string, err error) error { return withNote(err, operation(id)) }

// operation is the note of [mayBeDone].
func operation(id string) string {
	if id != "" {
		id = " (" + banktext.Line(id) + ")"
	}

	return "the operation" + id + " may have been done"
}

// noteRefusal gives the error of a 200 with an errCode and no data the note of
// this package in place of the client's own. Any other error stays as it is.
func noteRefusal(err error, note string) error {
	var refused *monobank.APIError
	if errors.As(err, &refused) && refused.StatusCode == http.StatusOK {
		return withNote(refused, note)
	}

	return err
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

// answerBody is the body of a 200 as far as it came.
type answerBody struct {
	bytes.Buffer

	arrived bool
}

// ReadFrom is what [io.Copy] calls once there is an answer with the expected
// status, even if not a byte of its body comes.
func (b *answerBody) ReadFrom(r io.Reader) (int64, error) {
	b.arrived = true

	return b.Buffer.ReadFrom(r)
}

// Truncate is what [monobank.Client.Do] calls before it repeats a read whose
// answer broke off: the next attempt starts anew.
func (b *answerBody) Truncate(n int) {
	b.Buffer.Truncate(n)
	b.arrived = false
}

// WholeAnswer tells it that no other answer is needed.
func (b *answerBody) WholeAnswer() bool { return jsonfield.Whole(b.Bytes()) }

// send sends req. err is for a request without a 200 or one of the statuses
// in also, as the client returns it. cut says why the body did not come
// whole; body is then what did come.
func (c *Client) send(req *http.Request, also ...int) (body []byte, cut, err error) {
	var b answerBody
	err = c.c.Do(req, &b, append(also, http.StatusOK)...)
	if b.arrived {
		return b.Bytes(), err, nil
	}

	return nil, nil, err
}

// sendWrite sends a write whose 200 has no body in the spec; a 204 says the
// same. id is the id of the operation, "" if the request has none. Whatever
// the body is, the write is done, unless there is an errCode in it, or there
// may have been one in the part that was cut off: see [jsonfield.Whole].
func (c *Client) sendWrite(req *http.Request, id string) error {
	body, cut, err := c.send(req, http.StatusNoContent)
	if err != nil {
		return noteRefusal(err, operation(id))
	}
	if jsonfield.Whole(body) {
		cut = nil
	}
	o, _ := parseAnswer(body, cut)
	if code := o.errCode(); code != "" {
		return mayBeDone(id, both(incomplete("the answer has errCode "+code), cut))
	}
	if cut != nil {
		return mayBeDone(id, cut)
	}

	return nil
}

// fetch sends req and returns the object the bank answered with.
func (c *Client) fetch(req *http.Request) (object, error) {
	body, cut, err := c.send(req)
	if err != nil {
		return nil, err
	}
	o, err := parseAnswer(body, cut)
	if err != nil {
		return nil, err
	}

	return o, nil
}

// parseAnswer reads body as one JSON object with nothing after it. If that
// is all there, it does not matter that the connection broke off afterwards;
// otherwise the error is cut, if there is one. The fields that could be read
// come with an error too.
func parseAnswer(body []byte, cut error) (object, error) {
	var o object
	err := jsonfield.Unmarshal(body, &o)
	switch {
	case err == nil && o == nil:
		return nil, incomplete("the answer is null")
	case err == nil:
		return o, nil
	case cut != nil:
		return firstFields(body), cut
	case len(bytes.TrimSpace(body)) == 0:
		return nil, undecodable(monobank.ErrEmptyResponse)
	default:
		return firstFields(body), undecodable(err)
	}
}

// firstFields returns the fields of a JSON object up to the first place that
// cannot be read, nil if there is none.
func firstFields(body []byte) object {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var o object
	for {
		name, err := dec.Token()
		if err != nil {
			return o
		}
		key, ok := name.(string)
		if !ok {
			return o // the closing brace
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return o
		}
		// A number at the very end may lack its last digits.
		if last := raw[len(raw)-1]; last >= '0' && last <= '9' && dec.InputOffset() == int64(len(body)) {
			return o
		}
		if o == nil {
			o = object{}
		}
		o[key] = raw
	}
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

// asText turns a number in each of names into a string, and any other value
// but a string into an empty one: the bank types its codes as text, and a
// number there is still the code.
func (o object) asText(names ...string) {
	for k, raw := range o {
		if string(raw) == "null" || !slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(k, name) }) {
			continue
		}
		var t lenient.Text
		_ = t.UnmarshalJSON(raw)
		o[k], _ = json.Marshal(string(t))
	}
}

// currencyAsNumber turns a ccy sent as text into the number that the
// exported types decode. One that is no currency code stays as it was.
func (o object) currencyAsNumber() {
	for k, raw := range o {
		var c wireCurrency
		if strings.EqualFold(k, fieldCurrency) && string(raw) != "null" && c.UnmarshalJSON(raw) == nil {
			o[k], _ = json.Marshal(int64(c))
		}
	}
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

	return jsonfield.Unmarshal(b, out)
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
	if code := o.errCode(); code != "" {
		what += ", but errCode " + code
	}

	return incomplete(what)
}

// errCode returns the bank's errCode in a form for the text of an error, ""
// if there is none.
func (o object) errCode() string {
	return banktext.Escape(banktext.Code(strings.TrimSpace(o.text("errCode"))))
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
	body, cut, err := c.send(req)
	if err != nil {
		return nil, noteRefusal(err, operation(id))
	}
	o, err := parseAnswer(body, cut)
	id = cmp.Or(id, o.text(fieldInvoiceID), o.text(fieldSubscriptionID))
	if len(o) == 0 && err != nil {
		return nil, mayBeDone(id, err)
	}
	got, bad := decode[T](o)
	*out = got
	if err == nil {
		err = o.need(bad, needs...)
	}

	return out, mayBeDone(id, err)
}

// readObject sends a read and reads its answer into out, of which it needs
// the fields named.
func readObject[T any](c *Client, req *http.Request, out *T, needs ...string) (*T, error) {
	o, err := c.fetch(req)
	if err != nil {
		return nil, err
	}
	o.currencyAsNumber()
	got, bad := decode[T](o)
	if err := o.need(bad, needs...); err != nil {
		return nil, err
	}
	*out = got

	return out, nil
}

// list returns the elements of the list name. A list that the spec does
// not require may be absent; null is an empty one, as the spec says of the
// T2P terminals. But with an errCode "no rows" is an error, and so is any list
// that the spec does not require: a refusal need not lack it.
func (o object) list(name string, required bool) ([]json.RawMessage, error) {
	raw := o.field(name)
	if raw == nil {
		if o.errCode() != "" || (required && !o.has(name)) {
			return nil, o.lacks(name)
		}

		return nil, nil
	}
	rows, err := o.rows(name)
	if code := o.errCode(); err == nil && code != "" && (!required || len(rows) == 0) {
		err = incomplete("the answer has errCode " + code)
	}

	return rows, err
}

// rows returns the elements of the list name, which the answer has.
func (o object) rows(name string) (rows []json.RawMessage, err error) {
	raw := o.field(name)
	if err := jsonfield.Unmarshal(raw, &rows); err != nil {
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
	if err := jsonfield.Unmarshal(raw, out); err != nil {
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
		err := jsonfield.Unmarshal(raw, &o)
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

// readInvoice reads the state of an invoice. An entry of cancelList or a
// finalAmount that cannot be used gives an error next to the state: without
// the entry a refund would go unseen, and 0 is not what was captured.
func readInvoice(o object) (*InvoiceStatusResponse, error) {
	refunds, refundsErr := readRefunds(o, "extRef", readCancelOp)
	o.drop(fieldCancelList)
	out, bad := decode[InvoiceStatusResponse](o)
	out.CancelList = refunds
	if err := o.need(bad, fieldInvoiceID, fieldStatus, fieldAmount, fieldCurrency); err != nil {
		return &out, err
	}

	return &out, both(unreadable(bad, "finalAmount"), refundsErr)
}

// both returns one error of a and b, either of which may be nil.
func both(a, b error) error {
	if a == nil || b == nil {
		return cmp.Or(a, b)
	}

	return &answerError{text: a.Error() + "; " + strings.TrimPrefix(b.Error(), "acquiring: "), causes: []error{a, b}}
}

// readRefunds reads the cancelList of an invoice or of a statement row; an
// invoice without refunds has none.
func readRefunds[T any](o object, idName string, read func(object) (T, error)) ([]T, error) {
	if o.field(fieldCancelList) == nil {
		return nil, nil
	}
	entries, err := o.rows(fieldCancelList) // the errCode of an invoice is data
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

	return out, unreadable(bad, "profitAmount", "agentFee", "splitReceiverList")
}

func readStatementRefund(o object) (StatementRefund, error) {
	out, bad := decode[StatementRefund](o)

	return out, o.need(bad, fieldAmount, fieldCurrency)
}

func readSubscriptionPayment(o object) (SubscriptionPayment, error) {
	o.currencyAsNumber()
	out, bad := decode[SubscriptionPayment](o)

	return out, o.need(bad, fieldStatus, fieldAmount, fieldCurrency)
}

// readSubscriptionListItem does not need a currency: the spec has no ccy in
// these rows.
func readSubscriptionListItem(o object) (SubscriptionListItem, error) {
	out, bad := decode[SubscriptionListItem](o)

	return out, o.need(bad, fieldSubscriptionID, fieldStatus, fieldAmount)
}

// readWalletCard needs what a card is charged by and shown as.
func readWalletCard(o object) (WalletCard, error) {
	o.asText("country")
	out, bad := decode[WalletCard](o)

	return out, o.need(bad, "cardToken", "maskedPan")
}

const (
	maxEmptyPages = 3
	maxSamePages  = 3
	maxStalePages = 10 // without a new row
)

// rowsPage is one page of a list as far as it could be read.
type rowsPage[T any] struct {
	rows []T
	pageNumber
}

// pageNumber is what a paged answer says of its place. A number it does not
// have is nil: [Pagination] cannot tell that from 0, which is the first page of
// a bank that counts from 0, and the number of pages of an empty list.
type pageNumber struct {
	Current *int `json:"currentPage"`
	Total   *int `json:"totalPages"`
}

// total returns the number of pages, 0 if the answer does not say.
func (n pageNumber) total() int {
	if n.Total == nil {
		return 0
	}

	return max(*n.Total, 0)
}

func (o object) pageNumber() pageNumber {
	var n pageNumber
	if json.Unmarshal(o.field("pagination"), &n) != nil {
		return pageNumber{} // a failed attempt may have filled a part of it
	}

	return n
}

// walkPages yields the rows of every page from the given one on. fetch
// returns a page, nil if there is none to go on from, and what is wrong with
// it. key returns what tells a row from every other one, "" if nothing does:
// a row that an earlier page has given is left out by it. The walk ends with an
// error if the bank does not follow the page number: another currentPage
// than the one asked for, or, with no currentPage, the same page maxSamePages
// times in a row while more are promised. So it does after maxEmptyPages in a
// row, as the number of pages is then hardly right, and after maxStalePages in
// a row without a new row: such pages yield nothing, so the caller could not
// stop the walk.
func walkPages[T comparable](
	ctx context.Context, page int, key func(T) string, yield func(T, error) bool, fetch func(page int) (*rowsPage[T], error),
) {
	var (
		none               T
		last, empty, stale int
		numbers            pageNumbers
		repeats            pageRepeats[T]
		given              = map[string]bool{}
	)
	if page == 0 {
		page = 1
	}
	for ; ; page++ {
		if err := ctx.Err(); err != nil {
			_ = yield(none, err)

			return
		}
		got, err := fetch(page)
		if got == nil {
			_ = yield(none, err)

			return
		}
		// A totalPages of 0 beside rows means nothing.
		if len(got.rows) == 0 && err == nil && got.Total != nil && *got.Total == 0 {
			return
		}
		if wrong := numbers.check(page, got.pageNumber); wrong != nil {
			_ = yield(none, wrong)

			return
		}
		if total := got.total(); total > 0 {
			last = total
		}
		if got.Current != nil {
			repeats = pageRepeats[T]{} // it is the page asked for, whatever its rows
		} else if repeats.count(got.rows, err) >= maxSamePages && page < last {
			_ = yield(none, incomplete(fmt.Sprintf("the same page %d times in a row, up to page %d of %d", maxSamePages, page, last)))

			return
		}
		stale++
		for _, row := range got.rows {
			if given[key(row)] {
				continue
			}
			stale = 0
			if !yield(row, nil) {
				return
			}
		}
		// Only now: rows alike on one page are the bank's own.
		for _, row := range got.rows {
			if id := key(row); id != "" {
				given[id] = true
			}
		}
		if err != nil {
			stale = 0
			if !yield(none, err) {
				return
			}
		}
		if last < 1 {
			if len(got.rows) > 0 || err != nil {
				_ = yield(none, errNoPageCount())
			}

			return
		}
		if page >= last {
			return
		}
		if len(got.rows) > 0 || err != nil {
			empty = 0
		} else if empty++; empty == maxEmptyPages {
			_ = yield(none, incomplete(fmt.Sprintf("%d empty pages in a row, up to page %d of %d", empty, page, last)))

			return
		}
		if stale >= maxStalePages {
			_ = yield(none, incomplete(fmt.Sprintf("%d pages in a row without a new row, up to page %d of %d", stale, page, last)))

			return
		}
	}
}

// pageNumbers compares the currentPage of the answers with the pages asked
// for. These count from 1. The spec points to that ("дефолт 1" for page, 1 as
// the example of currentPage) but does not say it outright, so the first
// currentPage of a walk settles whether the bank counts from 0.
type pageNumbers struct {
	settled bool
	offset  int // how much less than the page asked for currentPage is
}

// check takes the place of the answer to a request for page asked. A page past
// the end, where a list that shrank can leave the walk, may be answered with the
// last page: the spec says nothing about it.
func (n *pageNumbers) check(asked int, got pageNumber) error {
	if got.Current == nil {
		return nil
	}
	current := *got.Current
	if total := got.total(); total > 0 && total < asked {
		// Not settled, the count can start from 0 too. Nothing is lost if it
		// does not: the walk is past the end.
		if current == total-n.offset || (!n.settled && current == total-1) {
			return nil
		}
	}
	if !n.settled {
		n.settled = true
		if current == asked-1 {
			n.offset = 1
		}
	}
	if current != asked-n.offset {
		return incomplete(fmt.Sprintf("the answer has currentPage %d, but page %d was asked for", current, asked))
	}

	return nil
}

// pageRepeats counts how many times in a row the same page came. Empty pages
// in between do not matter.
type pageRepeats[T comparable] struct {
	rows  []T
	bad   string
	times int
}

// count takes the next page: its rows and the error for those that cannot be
// read. Without a readable row it cannot be told whether two pages are the
// same.
func (r *pageRepeats[T]) count(rows []T, err error) int {
	if len(rows) == 0 && err == nil {
		return 0
	}
	bad := ""
	if err != nil {
		bad = err.Error()
	}
	if len(rows) == 0 || bad != r.bad || !slices.Equal(rows, r.rows) {
		r.times = 0
	}
	r.rows, r.bad = rows, bad
	r.times++

	return r.times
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
