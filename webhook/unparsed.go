package webhook

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// ErrUnparsed is wrapped by the error [Options.OnError] receives for a
// signed event that [Parse] refuses when [Options.OnUnparsed] is not
// set. The error's text is [Unparsed.Message].
var ErrUnparsed = errors.New("monobank sent an event this SDK could not read")

// newIssueURL is the page that opens a new issue in the SDK's
// repository.
const newIssueURL = "https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/new"

// maxIssueURL bounds [Unparsed.IssueURL]. Browsers, proxies and GitHub
// accept a few KiB of URL; the event's shape is cut to stay below this.
const maxIssueURL = 6 << 10

// maxWord is the longest key or type value the report keeps.
const maxWord = 32

// Unparsed is a signed event that [Parse] refuses: a value of another
// JSON type than the SDK expects, or a body that is not JSON. The
// handler gives it to [Options.OnUnparsed].
//
// [Unparsed.LogValue] and [Unparsed.Format] show only the reason and the
// body's size: the body carries personal data.
type Unparsed struct {
	// Body is the request's body, byte for byte; X-Sign verified it. It
	// carries the account, the amounts, the balance, and the names and
	// IBANs of counterparties.
	Body []byte
	// Reason says why Parse refused the body: the path of the field and
	// what JSON type was expected and what came, for example
	// "data.statementItem.amount: expected an integer, got a string". It
	// never contains a value from the body.
	Reason string
}

// newUnparsed is the Unparsed of a body Parse refused.
func newUnparsed(body []byte) *Unparsed {
	return &Unparsed{Body: body, Reason: unparsedReason(body)}
}

// Message is a text for the developer: the reason, and a link that opens
// a new issue in the SDK's repository with [Unparsed.Report] filled in.
// Nothing is sent: the issue is created only if someone submits that
// form. OnError receives the same text when OnUnparsed is not set.
func (u Unparsed) Message() string { return u.err().Error() }

func (u Unparsed) err() error {
	return fmt.Errorf("%w: %s.\nPlease report it so we can fix it (nothing is sent automatically):\n%s",
		ErrUnparsed, u.reason(), u.IssueURL())
}

// Report is the text of the issue that [Unparsed.IssueURL] opens: the
// SDK and Go versions, the reason, and the event with every value
// replaced by its JSON type. Keys made of up to 32 Latin letters are
// kept, other keys are shown as "?", and the value of the top-level
// "type" is kept when it is such a word too. A body that is not JSON is
// reported by its length only. The shape is cut so the link stays under
// 6 KiB; the report then says so.
func (u Unparsed) Report() string {
	_, body := u.issue()

	return body
}

// IssueURL is a link to a new issue in the SDK's repository, with the
// title and [Unparsed.Report] filled in. It is under 6 KiB.
func (u Unparsed) IssueURL() string {
	title, body := u.issue()

	return issueLink(title, body)
}

// LogValue implements [slog.LogValuer]: the reason and the body's size,
// never the body.
func (u Unparsed) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("reason", u.reason()),
		slog.Int("bodyBytes", len(u.Body)),
	)
}

// Format prints, for every verb, the masked view that
// [Unparsed.LogValue] gives slog.
func (u Unparsed) Format(f fmt.State, verb rune) { redact.Format(f, verb, u.LogValue()) }

// reason is Reason, or one worked out from Body when the caller built an
// Unparsed without it.
func (u Unparsed) reason() string {
	if u.Reason != "" {
		return u.Reason
	}

	return unparsedReason(u.Body)
}

// issue is the issue's title and body, the event's shape cut until the
// link fits in maxIssueURL.
func (u Unparsed) issue() (title, body string) {
	reason := u.reason()
	title = "Webhook event the SDK cannot read: " + reason
	shape, isJSON, cut := eventShape(u.Body, maxIssueURL)
	for {
		body = reportText(reason, len(u.Body), shape, isJSON, cut)
		over := len(issueLink(title, body)) - maxIssueURL
		if over <= 0 || len(shape) == 0 {
			return title, body
		}
		// A byte of the shape is at most 3 in the link (%XX), so this
		// cuts at least what is needed, and not much more.
		n := max(len(shape)-(over+2)/3, 0)
		shape, cut = shape[:n], true
	}
}

func issueLink(title, body string) string {
	return newIssueURL + "?" + url.Values{"title": {title}, "body": {body}}.Encode()
}

func reportText(reason string, size int, shape []byte, isJSON, cut bool) string {
	var b strings.Builder
	b.WriteString("A personal webhook event that the SDK could not read.\n\n")
	b.WriteString("- SDK: " + monobank.UserAgent() + "\n")
	b.WriteString("- Reason: " + reason + "\n\n")
	if !isJSON {
		fmt.Fprintf(&b, "The body is not JSON the SDK can decode: %d bytes.\n", size)

		return b.String()
	}
	b.WriteString("The event, with every value replaced by its JSON type. Keys, and the value of \"type\", " +
		"are kept when they are words of up to 32 Latin letters; other keys are shown as \"?\".")
	if cut {
		b.WriteString(" The shape is cut to fit the link.")
	}
	b.WriteString("\n\n```\n")
	b.Write(shape)
	if cut {
		b.WriteString("...")
	}
	b.WriteString("\n```\n")

	return b.String()
}

// plainWord reports whether s is 1 to 32 ASCII letters: a field name or
// an event type, never an amount, an IBAN, a card number or a name in
// Cyrillic.
func plainWord(s string) bool {
	if s == "" || len(s) > maxWord {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}

	return true
}

// eventShape renders body with every value replaced by its JSON type, at
// most limit bytes of it; cut says it was longer. The output is ASCII.
// isJSON is false, and shape empty, when body is not JSON the standard
// decoder reads.
func eventShape(body []byte, limit int) (shape []byte, isJSON, cut bool) {
	if !json.Valid(body) {
		return nil, false, false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var w shapeWriter
	for len(w.b) <= limit {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return w.b, true, false
		}
		if err != nil {
			// json.Valid said otherwise; show what was rendered.
			return w.b, true, true
		}
		w.token(tok)
	}

	return w.b[:limit], true, true
}

// shapeLevel is an open object or array.
type shapeLevel struct {
	object bool
	// key is true when the next token of an object is a key.
	key   bool
	first bool
}

// shapeWriter renders the tokens of a JSON value as eventShape says.
type shapeWriter struct {
	b     []byte
	stack []shapeLevel
	// keyType is true when the next value is that of the top-level "type".
	keyType bool
}

func (w *shapeWriter) token(tok json.Token) {
	if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
		w.b = append(w.b, byte(d))
		w.stack = w.stack[:len(w.stack)-1]
		w.done()

		return
	}
	var top *shapeLevel
	if n := len(w.stack); n > 0 {
		top = &w.stack[n-1]
	}
	if top != nil && top.object && top.key {
		k, _ := tok.(string)
		w.key(top, k)

		return
	}
	if top != nil && !top.object {
		w.comma(top)
	}
	keepType := w.keyType
	w.keyType = false
	if d, ok := tok.(json.Delim); ok {
		w.b = append(w.b, byte(d))
		w.stack = append(w.stack, shapeLevel{object: d == '{', key: d == '{', first: true})

		return
	}
	w.value(tok, keepType)
	w.done()
}

// value writes the JSON type of a scalar token, or the token itself for
// the top-level "type" when it is a plain word.
func (w *shapeWriter) value(tok json.Token, keepType bool) {
	switch v := tok.(type) {
	case string:
		if keepType && plainWord(v) {
			w.b = strconv.AppendQuote(w.b, v)
		} else {
			w.b = append(w.b, "string"...)
		}
	case json.Number:
		w.b = append(w.b, "number"...)
	case bool:
		w.b = append(w.b, "boolean"...)
	default:
		w.b = append(w.b, "null"...)
	}
}

func (w *shapeWriter) key(top *shapeLevel, k string) {
	w.comma(top)
	top.key = false
	w.keyType = len(w.stack) == 1 && k == "type"
	if !plainWord(k) {
		k = "?"
	}
	w.b = strconv.AppendQuote(w.b, k)
	w.b = append(w.b, ':')
}

func (w *shapeWriter) comma(top *shapeLevel) {
	if !top.first {
		w.b = append(w.b, ',')
	}
	top.first = false
}

// done ends a value: in an object, a key comes next.
func (w *shapeWriter) done() {
	if n := len(w.stack); n > 0 && w.stack[n-1].object {
		w.stack[n-1].key = true
	}
}

// unparsedKey is the deduper's key of a body Parse refused: it has no
// transaction id that can be read.
func unparsedKey(body []byte) string {
	sum := sha256.Sum256(body)

	return "sha256:" + hex.EncodeToString(sum[:])
}

// unparsedReason says why Parse refuses body. It is built from the
// decoder's expectations and the JSON kinds in the body, never from the
// decoder's error text, which can quote a value ("number 1.5", or the
// strconv error epoch.Seconds wraps).
func unparsedReason(body []byte) string {
	if !json.Valid(body) {
		if _, ok := eventjson.Read(body); ok {
			return "the body is nested deeper than the decoder reads"
		}

		return "the body is not JSON"
	}
	if r, ok := mismatch(body, reflect.TypeFor[Response](), ""); ok {
		return r
	}

	return "the body could not be decoded"
}

// mismatch finds the first field of raw, in the order of t's fields,
// whose value cannot be decoded into the field's type. raw is valid
// JSON.
func mismatch(raw []byte, t reflect.Type, path string) (string, bool) {
	if !descends(t) {
		if json.Unmarshal(raw, reflect.New(t).Interface()) == nil {
			return "", false
		}

		return pathName(path) + ": expected " + expected(t) + ", got " + found(raw, t), true
	}
	switch firstByte(raw) {
	case '{':
	case 'n':
		return "", false // null leaves the struct as it is
	default:
		return pathName(path) + ": expected an object, got " + found(raw, t), true
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name := jsonName(&f)
		if name == "" {
			continue
		}
		sub := member(raw, name)
		if sub == nil {
			continue
		}
		sp := name
		if path != "" {
			sp = path + "." + name
		}
		if r, ok := mismatch(sub, f.Type, sp); ok {
			return r, true
		}
	}

	return "", false
}

// descends reports whether mismatch looks into the fields of t: a struct
// with JSON names (Response, Data, bank.Transaction). Money and
// epoch.Seconds have none: they are single values on the wire.
func descends(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	for i := range t.NumField() {
		if f := t.Field(i); jsonName(&f) != "" {
			return true
		}
	}

	return false
}

func jsonName(f *reflect.StructField) string {
	tag, ok := f.Tag.Lookup("json")
	if !ok || !f.IsExported() {
		return ""
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "-" {
		return ""
	}

	return name
}

// member is the value of key name in the object obj as the decoder would
// take it (a case-insensitive match, the last of repeated keys), or nil
// when there is none.
func member(obj []byte, name string) json.RawMessage {
	st := reflect.StructOf([]reflect.StructField{{
		Name: "V",
		Type: reflect.TypeFor[json.RawMessage](),
		Tag:  reflect.StructTag(`json:` + strconv.Quote(name)),
	}})
	v := reflect.New(st)
	if json.Unmarshal(obj, v.Interface()) != nil {
		return nil
	}
	raw, _ := v.Elem().Field(0).Interface().(json.RawMessage)

	return raw
}

func pathName(path string) string {
	if path == "" {
		return "body"
	}

	return path
}

// integer reports whether the field of type t holds a whole number: an
// integer kind, or Money or epoch.Seconds, which read one.
func integer(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	case reflect.Struct:
		return !descends(t)
	default:
		return false
	}
}

func expected(t reflect.Type) string {
	switch {
	case integer(t):
		return "an integer"
	case t.Kind() == reflect.String:
		return "a string"
	case t.Kind() == reflect.Bool:
		return "a boolean"
	case t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64:
		return "a number"
	default:
		return "a value of another kind"
	}
}

// found names the JSON kind of raw. For a number where an integer was
// expected it says why it does not fit, without its digits.
func found(raw []byte, t reflect.Type) string {
	switch firstByte(raw) {
	case '"':
		return "a string"
	case '{':
		return "an object"
	case '[':
		return "an array"
	case 't', 'f':
		return "a boolean"
	case 'n':
		return "null"
	}
	if !integer(t) {
		return "a number"
	}
	if bytes.ContainsAny(raw, ".eE") {
		return "a number with a fraction or an exponent"
	}

	return "an integer out of range"
}

func firstByte(raw []byte) byte {
	raw = bytes.TrimLeft(raw, " \t\r\n")
	if len(raw) == 0 {
		return 0
	}

	return raw[0]
}
