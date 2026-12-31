package acquiring

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/sameid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// This file reads the 200 answers of the bank. The rule, shared with
// monobank-rs: an answer about another object than the one asked for is an
// error, wherever it has the id, see [askedFor]. An answer to a write needs its
// id and status, a money row needs its id, status, amount and currency, where
// the spec lists them; any other field may be absent or unreadable and is then
// left empty.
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
	// field and missing are for [answerError.FieldAt].
	field   string
	missing bool
}

func (e *answerError) Error() string   { return e.text }
func (e *answerError) Unwrap() []error { return e.causes }

// UnusableAnswer marks the error as one of an answer that came, for
// laravelmonobank. See [jsonfield.Unusable].
func (*answerError) UnusableAnswer() {}

// FieldAt implements [undoc.FieldError], for the reports of undocumented API
// behaviour.
func (e *answerError) FieldAt() (path string, missing bool) { return e.field, e.missing }

// at is e, about the field at path.
func (e *answerError) at(path string, missing bool) *answerError {
	e.field, e.missing = path, missing

	return e
}

// fieldOf is the field that err is about.
func fieldOf(err error) (path string, missing bool) {
	if e, ok := errors.AsType[undoc.FieldError](err); ok {
		return e.FieldAt()
	}

	return "", false
}

// incomplete is the error of an answer that lacks something. The body is
// not empty, but it is as useless as one, so it matches the same sentinel.
func incomplete(what string) *answerError {
	return &answerError{text: "acquiring: " + what, causes: []error{monobank.ErrEmptyResponse}}
}

// undecodable is the error of a body that is not the JSON it should be.
func undecodable(err error) *answerError {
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

// noteRefusal gives the error of a 200 that says of an error the note of this package
// in place of the client's own. Any other error stays as it is.
func noteRefusal(err error, note string) error {
	var refused *monobank.APIError
	if errors.As(err, &refused) && refused.StatusCode == http.StatusOK {
		return withNote(refused, note)
	}

	return err
}

// beside returns the answer of a 200 that says of an error, nil for any other err: a
// write may have made something, and its id stands beside that.
func beside(err error) object { return firstFields(refusedBody(err)) }

// refusedBody is the body of a 200 that says of an error, nil for any other err.
func refusedBody(err error) []byte {
	var refused *monobank.APIError
	if !errors.As(err, &refused) || refused.StatusCode != http.StatusOK {
		return nil
	}

	return jsonfield.WithoutMark(refused.Body)
}

// withNote adds note, which says that a write may have taken effect.
func withNote(err error, note string) error {
	if err == nil {
		return nil
	}

	return notsent.OpenError(&answerError{
		text:   "acquiring: " + strings.TrimPrefix(err.Error(), "acquiring: ") + "; " + note,
		causes: []error{err},
	})
}

// errAnotherObject marks the error of an answer about something else than what
// was asked for. Its fields are as documented, so [report] passes over it.
var errAnotherObject = errors.New("acquiring: the answer is about another object")

// askedFor is the ID that a call names in its request, to compare with the same
// ID in the answer. The zero value is for a call that names none. A new one
// needs its line in repeated_ids_test.go: client_repeats_test.go of
// internal/undoc does not see it.
type askedFor struct {
	// field is its name in the answer, "" if there is none to compare.
	field, id string
	// rows is the list and part the object of the answer that may have the ID too.
	rows, part string
	// secret: the ID may not stand in the text of an error, as it charges a card
	// or names a customer.
	secret bool
	// own: the application made the ID and not the bank. It may be a UUID, which
	// iOS writes in upper case, so it is compared by [sameid.Equal].
	own bool
}

// name is the ID in a form for [mayBeDone].
func (a askedFor) name() string {
	if a.secret {
		return ""
	}

	return a.id
}

// check returns an error if o, the object of body, has the ID of something else,
// or has the ID twice. An ID of the bank is compared exactly, letter case
// included. One that did not come is no error here: [object.need] is for those
// that the spec promises. A row with the ID twice is passed over: [readRows]
// leaves it out.
func (a askedFor) check(body []byte, o object) error {
	if a.repeatedIn(body) {
		return undecodable(lenient.RepeatedError(a.field))
	}
	if a.part != "" && a.repeatedIn(o.field(a.part)) {
		return undecodable(lenient.RepeatedError(a.part + "." + a.field))
	}
	if a.id == "" || a.field == "" {
		return nil
	}
	places := []object{o}
	var rows []json.RawMessage
	if raw := o.field(a.rows); a.rows != "" && raw != nil && json.Unmarshal(raw, &rows) == nil {
		for _, row := range rows {
			places = append(places, firstFields(row))
		}
	}
	if a.part != "" {
		places = append(places, firstFields(o.field(a.part)))
	}
	for _, place := range places {
		came := place.text(a.field)
		if blankID(came) || came == a.id || a.own && sameid.Equal(came, a.id) {
			continue
		}
		text := "acquiring: the answer is about another " + a.field + " than the one asked for"
		if !a.secret {
			text = "acquiring: the answer has " + a.field + " " + banktext.Line(came) + ", but " + banktext.Line(a.id) + " was asked for"
		}

		return &answerError{text: text, causes: []error{monobank.ErrEmptyResponse, errAnotherObject}}
	}

	return nil
}

// repeatedIn reports whether body, a JSON object, has the ID twice.
func (a askedFor) repeatedIn(body []byte) bool {
	if a.id == "" || a.field == "" || len(body) == 0 {
		return false
	}
	_, twice := fieldsUpTo(body, 0)

	return twice[foldedName(a.field)]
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
func (b *answerBody) WholeAnswer() bool { return jsonfield.Whole(jsonfield.WithoutMark(b.Bytes())) }

// answer is a 200 as far as its body came, without a byte order mark. cut says why it did not come
// whole.
type answer struct {
	body []byte
	cut  error
	seen *undocopt.Answer
}

// send sends req. err is for a request without a 200 or one of the statuses
// in also, as the client returns it.
func (c *Client) send(req *http.Request, also ...int) (a answer, err error) {
	if err := reqtext.URL(req.URL, "acquiring", ErrInvalidRequest); err != nil {
		return answer{}, err
	}
	ctx, seen := undocopt.Watch(errcode.Strict(req.Context()))
	var b answerBody
	*req = *req.WithContext(ctx) // the same request: some marks are for one
	err = c.c.Do(req, &b, append(also, http.StatusOK)...)
	if b.arrived {
		return answer{jsonfield.WithoutMark(b.Bytes()), err, seen}, nil
	}

	return answer{}, err
}

// report looks for undocumented behaviour in a, of which the call made out,
// of the type that has the names of the body, or err. An answer that broke off
// is passed over. So is one that the call cannot use and that has an errCode,
// which err names: it explains why. Such an answer gets here only where the
// code is data beside the state, see [errcode.Data]. One about another object is
// passed over too.
func report[T any](a answer, out *T, err error) {
	if errors.Is(err, errAnotherObject) {
		return
	}
	if err != nil && (len(bytes.TrimSpace(a.body)) == 0 || a.cut != nil && !jsonfield.Whole(a.body) || lenient.ReadFailure(a.body) != (lenient.Failure{})) {
		return
	}
	if out == nil {
		out = new(T)
	}
	a.seen.Decoded(out, a.body, err)
	a.seen.Currencies(ccy.Outside, fieldCurrency, fieldCancelList+"[]."+fieldCurrency)
	a.seen.Done()
}

// sendWrite sends a write whose 200 has no body in the spec; a 204 says the
// same. The write is done if the body is empty or one JSON value without an
// errCode, an errorCode or an errorDescription. Anything else may not be from
// the bank at all, such as a page of a proxy, or may have had one of these in
// the part that was cut off: see [jsonfield.Whole]. An answer about something
// else than asked is an error too.
func (c *Client) sendWrite(req *http.Request, asked askedFor) error {
	a, err := c.send(req, http.StatusNoContent)
	if err != nil {
		return noteRefusal(err, operation(asked.name()))
	}
	if jsonfield.Whole(a.body) {
		o, twice := fieldsUpTo(a.body, 0)
		for _, name := range []string{"errCode", "errorCode", "errorDescription"} {
			if twice[foldedName(name)] {
				return mayBeDone(asked.name(), undecodable(lenient.RepeatedError(name)))
			}
		}

		return mayBeDone(asked.name(), asked.check(a.body, o))
	}
	why := a.cut
	if why == nil {
		var value json.RawMessage
		err := jsonfield.Unmarshal(a.body, &value)
		if err == nil || len(bytes.TrimSpace(a.body)) == 0 {
			return nil // nothing, or a value that has no id
		}
		why = undecodable(err)
	}
	// What could be read may tell why.
	if said := firstFields(a.body).failure().String(); said != "" {
		why = both(incomplete("the answer has "+said), why)
	}

	return mayBeDone(asked.name(), why)
}

// fetch sends a read about asked. make makes the T, which has the names of the body, of
// the object the bank answered with. rowLists are the lists that it reads row by
// row, see [parseAnswer].
func fetch[T any](c *Client, req *http.Request, asked askedFor, make func(object) (*T, error), rowLists ...string) (*T, error) {
	a, err := c.send(req)
	if err != nil {
		return nil, err
	}
	var out *T
	o, err := parseAnswer[T](a.body, a.cut, rowLists...)
	if err == nil {
		err = asked.check(a.body, o)
	}
	if err == nil {
		out, err = make(o)
	}

	report(a, out, err)

	return out, err
}

// parseAnswer reads body as one JSON object with nothing after it. T has the
// names of its fields: one of them that is repeated is an error. The lists
// rowLists are not looked into: the caller checks their rows one by one, so that
// one with a repeated field does not cost the others. If the object
// is all there, it does not matter that the connection broke off afterwards;
// otherwise the error is cut, if there is one. The fields that could be read
// come with an error too.
func parseAnswer[T any](body []byte, cut error, rowLists ...string) (object, error) {
	var o object
	err := jsonfield.Unmarshal(body, &o)
	switch {
	case err == nil && o == nil:
		return nil, incomplete("the answer is null")
	case err == nil:
		if err := lenient.Repeated(body, new(T), rowLists...); err != nil {
			return firstFields(lenient.Once(body, new(T))), undecodable(err)
		}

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
// cannot be read, nil if there is none. If that place is in a field that is an
// object itself, the field has what could be read of it, one level deep: the id
// of a new key is there. A field that came twice is left out: which value the
// bank means is not known.
func firstFields(body []byte) object {
	o, _ := fieldsUpTo(body, 1)

	return o
}

// foldedName is name in a form that is the same for all the spellings that
// encoding/json reads into one field.
func foldedName(name string) string { return strings.ToLower(strings.ToUpper(name)) }

// fieldsUpTo is [firstFields] with the names that came twice, as [foldedName]
// writes them.
func fieldsUpTo(body []byte, deeper int) (o object, twice map[string]bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil
	}
	seen := map[string]bool{}
	twice = map[string]bool{}
	for {
		name, err := dec.Token()
		if err != nil {
			return o, twice
		}
		key, ok := name.(string)
		if !ok {
			return o, twice // the closing brace
		}
		folded := foldedName(key)
		if seen[folded] && !twice[folded] {
			twice[folded] = true
			o.drop(key)
		}
		seen[folded] = true
		value := bytes.TrimLeft(body[dec.InputOffset():], ": \t\r\n")
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			if deeper == 0 || twice[folded] {
				return o, twice
			}
			inner, _ := fieldsUpTo(value, deeper-1)
			if raw, err = json.Marshal(inner); err != nil || len(inner) == 0 {
				return o, twice
			}
			if o == nil {
				o = object{}
			}
			o[key] = raw

			return o, twice
		}
		// A number at the very end may lack its last digits.
		if last := raw[len(raw)-1]; last >= '0' && last <= '9' && dec.InputOffset() == int64(len(body)) {
			return o, twice
		}
		if twice[folded] {
			continue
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
				return (&answerError{text: "acquiring: the answer has a " + name + " that cannot be read", causes: []error{err}}).at(name, false)
			}
		}
	}

	return nil
}

// need returns an error for the first of names that is absent, null, blank
// or in bad. The currency also has to be a code, 1 to 999.
func (o object) need(bad map[string]error, names ...string) error {
	for _, name := range names {
		raw := o.field(name)
		if err := unreadable(bad, name); err != nil {
			if e, ok := errors.AsType[*answerError](err); ok && blank(raw) {
				e.missing = true
			}

			return o.withCode(err)
		}
		if raw == nil || blank(raw) {
			return o.lacks(name)
		}
		if name == fieldCurrency {
			if err := checkCurrency(raw); err != nil {
				return o.withCode(err)
			}
		}
	}

	return nil
}

func checkCurrency(raw json.RawMessage) error {
	var c wireCurrency
	if err := c.UnmarshalJSON(raw); err != nil || c == 0 {
		// 0 is no currency, as if none had come.
		zero := err == nil && c == 0

		return (&answerError{text: "acquiring: the answer has a ccy that is not a currency code"}).at(fieldCurrency, zero)
	}

	return nil
}

// withoutOddCurrency removes a ccy that is a number outside 1 to 999, where the
// answer may come without one: it names no currency. The types themselves
// refuse it, as webhooks decode them. [report] tells of it.
func (o object) withoutOddCurrency() {
	if ccy.Outside(o.field(fieldCurrency)) {
		o.drop(fieldCurrency)
	}
}

// optionalCurrency returns an error for a ccy that is there and is no
// currency code. One that is null, blank or 0 is no currency, as if none had
// come; see [object.withoutOddCurrency] for a number out of the range.
func (o object) optionalCurrency() error {
	var c wireCurrency
	raw := o.field(fieldCurrency)
	if raw == nil || c.UnmarshalJSON(raw) == nil && c == 0 {
		return nil
	}

	return checkCurrency(raw)
}

// lacks is the error of an answer without name.
func (o object) lacks(name string) error {
	return o.withCode(incomplete("the answer has no "+name).at(name, true))
}

// withCode adds what the bank says of an error to err, if it does: it tells why.
func (o object) withCode(err error) error {
	said := o.failure().String()
	if said == "" {
		return err
	}

	return (&answerError{text: err.Error() + ", but " + said, causes: []error{err}}).at(fieldOf(err))
}

// failure returns what the fields that came say of an error.
func (o object) failure() (f lenient.Failure) {
	for name, field := range map[string]*lenient.Field{
		"errCode": &f.ErrCode, "errorCode": &f.ErrorCode, "errorDescription": &f.ErrorDescription,
	} {
		_ = field.UnmarshalJSON(o.field(name)) // it never fails
	}

	return f
}

// needAny returns an error if none of names has a value that can be read.
// It is for the answers of which the spec requires no field at all.
func (o object) needAny(bad map[string]error, names ...string) error {
	for _, name := range names {
		if raw := o.field(name); raw != nil && !blank(raw) && unreadable(bad, name) == nil {
			return nil
		}
	}
	err := incomplete("the answer has no "+names[0]).at(names[0], true)
	if other := unreadable(bad, names...); other != nil {
		err.at(fieldOf(other)) // one came, but not as the spec says
	}

	return err // an answer with an errCode does not get here
}

// readWrite sends a write once and reads its answer into out, of which it
// needs the fields named. If
// the answer cannot be used, the error says that the operation may have
// been done, and what could be read comes with it.
func readWrite[T any](c *Client, req *http.Request, out *T, asked askedFor, needs ...string) (*T, error) {
	id := asked.name()
	a, err := c.send(req)
	if err != nil {
		o := beside(err)
		_, lost := decodeInvoiceOr(refusedBody(err), o, out)
		err = noteRefusal(err, operation(cmp.Or(id, o.text(fieldInvoiceID), o.text(fieldSubscriptionID))))
		if !slices.ContainsFunc(needs, func(name string) bool { return o.field(name) != nil && !blank(o.field(name)) }) &&
			(o == nil || !errcode.DataBeside(req.Context(), refusedBody(err))) {
			return nil, err
		}
		if lost != nil {
			err = notsent.OpenError(both(err, lost))
		}

		return out, err
	}
	o, err := parseAnswer[T](a.body, a.cut, fieldCancelList)
	id = cmp.Or(id, o.text(fieldInvoiceID), o.text(fieldSubscriptionID))
	if len(o) == 0 && err != nil {
		report(a, out, err)

		return nil, mayBeDone(id, err)
	}
	bad, lost := decodeInvoiceOr(a.body, o, out)
	if err == nil {
		err = asked.check(a.body, o)
	}
	if err == nil {
		err = o.need(bad, needs...)
	}
	if more, ok := any(out).(interface{ check() error }); ok && err == nil {
		err = more.check()
	}
	if err == nil || lost != nil && err.Error() != lost.Error() {
		err = both(err, lost)
	}
	report(a, out, err)

	return out, mayBeDone(id, err)
}

// decodeInvoiceOr is [decode] of o, the fields of body, into out. The refunds of
// an invoice are read one by one: by them a merchant decides whether to refund
// again, so lost is the error of those that cannot be used. It goes beside any
// other error, or CancelList would look complete.
func decodeInvoiceOr[T any](body []byte, o object, out *T) (bad map[string]error, lost error) {
	inv, ok := any(out).(*InvoiceStatusResponse)
	if !ok {
		*out, bad = decode[T](o)

		return bad, nil
	}
	refunds, lost := readRefunds(o, "extRef", readCancelOp)
	o.drop(fieldCancelList)
	*inv, bad = decode[InvoiceStatusResponse](o)
	inv.CancelList = refunds
	if _, twice := fieldsUpTo(body, 0); twice[foldedName(fieldCancelList)] {
		lost = undecodable(lenient.RepeatedError(fieldCancelList))
	}

	return bad, lost
}

// readObject sends a read about asked and reads its answer into out, of which it needs
// the fields named.
func readObject[T any](c *Client, req *http.Request, out *T, asked askedFor, needs ...string) (*T, error) {
	return fetch(c, req, asked, func(o object) (*T, error) {
		o.currencyAsNumber()
		got, bad := decode[T](o)
		if err := o.need(bad, needs...); err != nil {
			return nil, err
		}
		*out = got

		return out, nil
	})
}

// list returns the elements of the list name. Only one that is not required may
// be absent: without it an answer does not say that there is nothing. null is
// an empty list, as the spec says of the T2P terminals.
func (o object) list(name string, required bool) ([]json.RawMessage, error) {
	raw := o.field(name)
	if raw == nil {
		if required && !o.has(name) && !o.countsNone() {
			return nil, o.lacks(name)
		}

		return nil, nil
	}
	var rows []json.RawMessage
	if err := jsonfield.Unmarshal(raw, &rows); err != nil {
		return nil, (&answerError{text: "acquiring: the answer has a " + name + " that is not a list", causes: []error{err}}).at(name, false)
	}

	return rows, nil
}

// readList sends a read about asked and reads the list name of its answer. A
// row that cannot be read is left out, as in [readRows], which is for the lists
// of money. model is the body around the rows.
func readList[T, Row any](c *Client, req *http.Request, asked askedFor, name string, required bool, model func([]Row) *T) ([]Row, error) {
	var out rowerr.List[Row]
	_, err := fetch(c, req, asked, func(o object) (*T, error) {
		if _, err := o.list(name, required); err != nil {
			return nil, err
		}
		if raw := o.field(name); raw != nil {
			if err := jsonfield.Unmarshal(raw, &out); err != nil {
				return nil, undecodable(err)
			}
		}

		return model(out.Rows), lostRows(name, "", out.Lost)
	}, name)

	return out.Rows, err
}

// readRows reads the rows of the list name one by one. The rows that read
// says are unusable are left out and named in the error, by position and by
// the field idName: one bad row must neither pass for an empty one nor hide
// the others. So is a row that has the ID of asked twice.
func readRows[T any](name, idName string, asked askedFor, rows []json.RawMessage, read func(object) (T, error)) ([]T, error) {
	if rows == nil {
		return nil, nil
	}
	out := make([]T, 0, len(rows))
	var bad []rowerr.Lost
	for i, raw := range rows {
		err := rowerr.NotObject(raw)
		var row T
		if err == nil {
			err = lenient.RepeatedInRow(raw, &row)
		}
		if err == nil && asked.repeatedIn(raw) {
			err = lenient.RepeatedError(asked.field)
		}
		if err == nil {
			var o object
			if err = jsonfield.Unmarshal(raw, &o); err == nil {
				row, err = read(o)
			}
		}
		if err == nil {
			out = append(out, row)

			continue
		}
		field, missing := fieldOf(err)
		field = cmp.Or(field, rowerr.FieldOf(err))
		bad = append(bad, rowerr.Lost{Index: i, Field: field, Missing: missing, Err: err, Raw: raw})
	}

	return out, lostRows(name, idName, bad)
}

// lostRows is the error for the rows of the list name that were left out, nil
// if there are none. idName is the field with the ID of a payment, by which the
// merchant finds the row, "" for a list without one.
func lostRows(name, idName string, lost []rowerr.Lost) error {
	const prefix = "acquiring: rows that cannot be used: "

	return rowerr.New(name, lost, prefix, func(l rowerr.Lost) error {
		text := strings.TrimPrefix(strings.TrimPrefix(l.Err.Error(), prefix), "acquiring: ")

		at := fmt.Sprintf("%s[%d]", name, l.Index)
		if o := firstFields(l.Raw); idName != "" && o.text(idName) != "" {
			at += " (" + idName + " " + banktext.Line(o.text(idName)) + ")"
		}

		return (&answerError{text: prefix + at + ": " + text, causes: []error{l.Err}}).at(l.Field, l.Missing)
	})
}

// readInvoice reads the state of an invoice. An entry of cancelList or a
// finalAmount that cannot be used gives an error next to the state: without
// the entry a refund would go unseen, and 0 is not what was captured. The error
// has no [monobank.RowError]: by this list a merchant decides whether to refund
// again.
func readInvoice(o object) (*InvoiceStatusResponse, error) {
	out := new(InvoiceStatusResponse)
	bad, lost := decodeInvoiceOr(nil, o, out) // a repeated field does not get here
	lost = both(unreadable(bad, "finalAmount"), lost)

	return out, both(o.need(bad, fieldInvoiceID, fieldStatus, fieldAmount, fieldCurrency), lost)
}

// both returns one error of a and b, either of which may be nil.
func both(a, b error) error {
	if a == nil || b == nil {
		return cmp.Or(a, b)
	}

	return (&answerError{text: a.Error() + "; " + strings.TrimPrefix(b.Error(), "acquiring: "), causes: []error{a, b}}).at(fieldOf(a))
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

	refunds, err := readRows(fieldCancelList, idName, askedFor{}, entries, read)

	return refunds, rowerr.Nested(err)
}

// readCancelOp needs the status. The spec does not require the amount and
// the currency of an entry; when they are there, they have to be readable. A
// currency that is blank, 0 or a number outside 1 to 999 is none.
func readCancelOp(o object) (CancelOp, error) {
	o.withoutOddCurrency()
	out, bad := decode[CancelOp](o)
	if err := o.need(bad, fieldStatus); err != nil {
		return out, err
	}
	if err := unreadable(bad, fieldAmount); err != nil {
		return out, err
	}

	return out, o.optionalCurrency()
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
	// raw are all the rows as they came.
	raw []json.RawMessage
	pageNumber
}

// lostTexts returns the text of each row that err is about.
func (p *rowsPage[T]) lostTexts(err error) []string {
	rows := rowerr.Of(err)
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = string(p.raw[row.Index])
	}

	return out
}

// hasNew reports whether the page has a row that is neither in given nor on the
// page before, of whose rows each stands for one: without a key nothing else
// tells a row given once more from another one alike. lost and lostBefore are
// the texts of the rows that cannot be read.
func (p *rowsPage[T]) hasNew(before *rowsPage[T], key func(T) string, given map[string]bool, lost, lostBefore []string) bool {
	left := map[any]int{}
	for _, row := range before.rows {
		left[row]++
	}
	for _, text := range lostBefore {
		left[text]++
	}
	isNew := func(row any) bool { left[row]--; return left[row] < 0 }

	return slices.ContainsFunc(p.rows, func(row T) bool { return !given[key(row)] && isNew(row) }) ||
		slices.ContainsFunc(lost, func(text string) bool { return isNew(text) })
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

// countsNone reports whether the answer says itself that its list is empty.
func (o object) countsNone() bool {
	var n struct {
		Items *int `json:"totalItems"`
	}

	return json.Unmarshal(o.field("pagination"), &n) == nil && n.Items != nil && *n.Items == 0
}

func (o object) pageNumber() pageNumber {
	var n pageNumber
	if json.Unmarshal(o.field("pagination"), &n) != nil {
		return pageNumber{} // a failed attempt may have filled a part of it
	}

	return n
}

// walkPages yields the rows of every page from the given one on, and after them
// an error for each that cannot be read. fetch returns a page and the error of
// its rows, or no page and what ends the walk. key returns what tells a row
// from every other one, "" if nothing does: a row that an earlier page has
// given is left out by it. The walk ends with an error if the bank does not
// follow the page number: another currentPage than the one asked for, rows of
// a page past its own totalPages (with no currentPage only if one of them is
// new: a bank may give its last page once more), or, with no currentPage, the
// same page maxSamePages times in a row while more are promised. So it does
// after maxEmptyPages in a row, as the number of pages is then hardly right,
// and after maxStalePages in a row without a new row, readable or not: the
// caller could not stop at a page that yields nothing.
func walkPages[T comparable](
	ctx context.Context, page int, key func(T) string, yield func(T, error) bool, fetch func(page int) (*rowsPage[T], error),
) {
	var (
		none               T
		last, empty, stale int
		numbers            pageNumbers
		repeats            pageRepeats[T]
		given              = map[string]bool{}
		keyless            = map[T]bool{} // the rows without a key
		before             = &rowsPage[T]{}
		lostBefore         []string
		reported           = map[string]bool{} // the texts of the rows that cannot be read
	)
	if page == 0 {
		page = 1
	}
	for ; ; page++ {
		if err := nilctx.Err(ctx); err != nil {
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
		if wrong := numbers.check(page, got.pageNumber, len(got.rows) > 0 || err != nil); wrong != nil {
			_ = yield(none, wrong)

			return
		}
		lost := got.lostTexts(err)
		if total := got.total(); got.Current == nil && total > 0 && total < page {
			if got.hasNew(before, key, given, lost, lostBefore) {
				_ = yield(none, incomplete(fmt.Sprintf("the answer to page %d has new rows, but totalPages %d", page, total)))
			}

			return
		} else if total > 0 {
			last = total
		}
		before, lostBefore = got, lost
		if got.Current != nil {
			repeats = pageRepeats[T]{} // it is the page asked for, whatever its rows
		} else if repeats.count(got.rows, lost) >= maxSamePages && page < last {
			_ = yield(none, incomplete(fmt.Sprintf("the same page %d times in a row, up to page %d of %d", maxSamePages, page, last)))

			return
		}
		stale++
		for _, row := range got.rows {
			id := key(row)
			if given[id] {
				continue
			}
			// Two without a key may be alike, so each is given, but one that
			// equals an earlier one does not show that the walk moves on.
			if id != "" || !keyless[row] {
				stale = 0
			}
			if id == "" {
				keyless[row] = true
			}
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
		for i, row := range rowerr.Of(err) {
			if !reported[lost[i]] {
				reported[lost[i]] = true
				stale = 0
			}
			if !yield(none, row) {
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
// last page: the spec says nothing about it. Rows of the page asked for itself
// cannot be past the end, so then totalPages is wrong and there may be more;
// hasRows counts those that cannot be read too. That holds for the first answer
// of a walk as well, whether the bank counts from 0 or from 1.
func (n *pageNumbers) check(asked int, got pageNumber, hasRows bool) error {
	if got.Current == nil {
		return nil
	}
	current := *got.Current
	total := got.total()
	past := total > 0 && total < asked
	if past {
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
	if past && hasRows {
		return incomplete(fmt.Sprintf("the answer has rows and currentPage %d, but totalPages %d", current, total))
	}

	return nil
}

// pageRepeats counts how many times in a row the same page came. Empty pages
// in between do not matter.
type pageRepeats[T comparable] struct {
	rows  []T
	bad   []string
	times int
}

// count takes the next page: its rows and the texts of those that cannot be
// read.
func (r *pageRepeats[T]) count(rows []T, bad []string) int {
	if len(rows) == 0 && len(bad) == 0 {
		return 0
	}
	if !slices.Equal(bad, r.bad) || !slices.Equal(rows, r.rows) {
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

// UnmarshalJSON implements [json.Unmarshaler]. A blank text is 0, no
// currency. null leaves the code as it was, as it does for a plain number.
func (c *wireCurrency) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '"' {
		return (*ccy.Code)(c).UnmarshalJSON(data)
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	code, ok := currency.Parse(s)
	if !ok && strings.TrimSpace(s) != "" {
		return errors.New("acquiring: ccy is not a currency code")
	}
	*c = wireCurrency(code)

	return nil
}
