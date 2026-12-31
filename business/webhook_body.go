package business

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// The body of a payment webhook is read by a table of fields and not by
// encoding/json, which would take a missing or null reverse for false (a
// reversal would look like money received), the last of repeated keys, and
// Reverse for reverse.
//
// What is refused, and the text of the reason, is as in monobank-rs. A
// reason is made of the paths in the table and the names of JSON types,
// never of a value or a parser's error, which can quote one.

// webhookKind is the JSON type a field must have, as a reason names it.
type webhookKind string

const (
	kindObject  webhookKind = "an object"
	kindString  webhookKind = "a string"
	kindInteger webhookKind = "an integer"
	// kindDecimal is a number, or a string that holds one.
	kindDecimal webhookKind = "a number"
	kindBoolean webhookKind = "a boolean"
)

// webhookField is a field of the body. An optional one may be null or
// absent.
type webhookField struct {
	path     []string
	kind     webhookKind
	required bool
	// set stores a value of the right type; nil when the value is stored by
	// readWebhookPayment, after a check of its own.
	set func(p *WebhookPayment, v any)
}

// webhookFields are the fields in the order of [WebhookPayment], a parent
// before its children. The first one of a wrong type gives the reason.
var webhookFields = []webhookField{
	{[]string{"payment"}, kindObject, true, nil},
	{[]string{"payment", "id"}, kindString, true, func(p *WebhookPayment, v any) { p.ID, _ = v.(string) }},
	{[]string{"payment", "externalReference"}, kindString, false, func(p *WebhookPayment, v any) { p.ExternalReference, _ = v.(string) }},
	{[]string{"payment", "time"}, kindInteger, true, nil},
	{[]string{"payment", "completedTime"}, kindInteger, false, nil},
	{[]string{"payment", "description"}, kindString, false, func(p *WebhookPayment, v any) { p.Description, _ = v.(string) }},
	{[]string{"payment", "amount"}, kindDecimal, true, nil},
	{[]string{"payment", "currencyCode"}, kindString, true, func(p *WebhookPayment, v any) { p.CurrencyCode, _ = v.(string) }},
	{[]string{"payment", "receiptId"}, kindString, false, func(p *WebhookPayment, v any) { p.ReceiptID, _ = v.(string) }},
	{[]string{"payment", "salaryRegistryId"}, kindString, false, func(p *WebhookPayment, v any) { p.SalaryRegistryID, _ = v.(string) }},
	{[]string{"payment", "counterEdrpou"}, kindString, false, func(p *WebhookPayment, v any) { p.CounterEdrpou, _ = v.(string) }},
	{[]string{"payment", "counterIban"}, kindString, false, func(p *WebhookPayment, v any) { p.CounterIBAN, _ = v.(string) }},
	{[]string{"payment", "companyIban"}, kindString, false, func(p *WebhookPayment, v any) { p.CompanyIBAN, _ = v.(string) }},
	{[]string{"payment", "counterName"}, kindString, false, func(p *WebhookPayment, v any) { p.CounterName, _ = v.(string) }},
	{[]string{"payment", "reverse"}, kindBoolean, true, func(p *WebhookPayment, v any) { p.Reverse, _ = v.(bool) }},
	{[]string{"payment", "status"}, kindString, true, func(p *WebhookPayment, v any) {
		s, _ := v.(string)
		p.Status = OperationStatus(s)
	}},
	{[]string{"payment", "ultimateDebit"}, kindObject, false, func(p *WebhookPayment, _ any) { p.UltimateDebit = &StatementUltimateDebit{} }},
	{[]string{"payment", "ultimateDebit", "name"}, kindString, false, func(p *WebhookPayment, v any) { p.UltimateDebit.Name, _ = v.(string) }},
	{[]string{"payment", "ultimateDebit", "idCode"}, kindString, false, func(p *WebhookPayment, v any) { p.UltimateDebit.IDCode, _ = v.(string) }},
}

// readWebhookPayment reads the payment of body. reason is empty when it was
// read, and otherwise says why it was not; p is then empty.
func readWebhookPayment(body []byte) (p WebhookPayment, reason string) {
	p, reason = readWebhookFields(body)
	if reason == "" {
		reason = repeatedKey(body)
	}
	switch {
	case reason == "":
		return p, ""
	case !utf8.Valid(body):
		// Whatever else is wrong, monobank-rs names this first.
		return WebhookPayment{}, "the body holds bytes that are not UTF-8"
	default:
		return WebhookPayment{}, reason
	}
}

// repeatedKey says which key of a payment event its object has twice, also of
// the ones that are not read; "" when none does. Names are compared exactly,
// as readWebhookFields reads them.
func repeatedKey(body []byte) string {
	path, isJSON := webhookModels().RepeatedKey(body, reflect.TypeFor[webhookBody](), undoc.ExactKeys)
	switch {
	case !isJSON: // eventjson has read it, and has no limit of depth
		return "the body is nested deeper than the decoder reads"
	case path != "":
		return undoc.RepeatedReason(path, "duplicate field")
	default:
		return ""
	}
}

func readWebhookFields(body []byte) (p WebhookPayment, reason string) {
	root, ok := eventjson.Read(body)
	if !ok {
		return p, "the body is not JSON"
	}
	if _, isObject := root.(eventjson.Object); !isObject {
		return p, "body: " + mismatchText(kindObject, root, body, nil)
	}
	for _, f := range webhookFields {
		last := len(f.path) - 1
		parent := root
		for _, key := range f.path[:last] {
			parent = eventjson.Once(parent, key)
		}
		object, isObject := parent.(eventjson.Object)
		if !isObject {
			continue // an optional parent that is not there
		}
		value, found, single := object.Member(f.path[last])
		name := strings.Join(f.path, ".")
		switch {
		case !single:
			return p, name + ": duplicate field"
		case !found && f.required:
			return p, name + ": missing"
		case !found, value == nil && !f.required:
			continue
		case !f.kind.accepts(value):
			return p, name + ": " + mismatchText(f.kind, value, body, f.path)
		}
		if f.set != nil {
			f.set(&p, value)
		}
	}

	// These have the right type and still cannot be used. They come after
	// every type, as in monobank-rs. An empty id or status would give
	// different payments one dedup key, and an amount without a currency is no
	// amount.
	switch {
	case strings.TrimSpace(p.ID) == "":
		return p, "payment.id: empty"
	case strings.TrimSpace(p.CurrencyCode) == "":
		return p, "payment.currencyCode: empty"
	case strings.TrimSpace(string(p.Status)) == "":
		return p, "payment.status: empty"
	case isNumber(p.CurrencyCode) && !isCurrencyNumber(p.CurrencyCode):
		return p, "payment.currencyCode: an integer out of range"
	}
	payment := eventjson.Once(root, "payment")
	for _, t := range []struct {
		key string
		to  *epoch.Seconds
	}{{"time", &p.Time}, {"completedTime", &p.CompletedTime}} {
		value := eventjson.Once(payment, t.key)
		if value == nil {
			continue
		}
		if *t.to, ok = webhookTime(value); !ok {
			return p, "payment." + t.key + ": an integer out of range"
		}
	}
	switch amount := eventjson.Once(payment, "amount").(type) {
	case json.Number:
		if !amountInRange(string(amount)) {
			return p, "payment.amount: a number out of range"
		}
		p.Amount = amount
	case string:
		if !isJSONNumber(amount) || !amountInRange(amount) {
			return p, "payment.amount: expected a number, got a string"
		}
		p.Amount = json.Number(amount)
	}

	return p, ""
}

// isNumber reports whether s is a number, of any length, and not a name.
func isNumber(s string) bool {
	digits := strings.TrimLeft(s, "+-")

	return digits != "" && strings.Trim(digits, "0123456789") == ""
}

// isCurrencyNumber reports whether s is a currency code. A name is not looked
// at: the bank may send one that the SDK does not know yet.
func isCurrencyNumber(s string) bool {
	_, ok := currency.Parse(s)

	return ok
}

// accepts reports whether v, as eventjson reads it, has the type k.
func (k webhookKind) accepts(v any) bool {
	switch v := v.(type) {
	case eventjson.Object:
		return k == kindObject
	case string:
		return k == kindString || k == kindDecimal
	case bool:
		return k == kindBoolean
	case json.Number:
		return k == kindDecimal || k == kindInteger && isInteger64(string(v))
	default:
		return false
	}
}

// isInteger64 reports whether s is an integer that fits in 64 bits, signed or
// not. A time past int64 is then out of range, and not of another type.
func isInteger64(s string) bool {
	_, signed := strconv.ParseInt(s, 10, 64)
	_, unsigned := strconv.ParseUint(s, 10, 64)

	return signed == nil || unsigned == nil
}

// mismatchText says that the value v at path is not of type want.
func mismatchText(want webhookKind, v any, body []byte, path []string) string {
	var got string
	switch v := v.(type) {
	case nil:
		got = "null"
	case bool:
		got = "a boolean"
	case string:
		got = "a string"
	case eventjson.Object:
		got = "an object"
	case json.Number:
		switch {
		case isInteger64(string(v)):
			got = "an integer"
		case strings.ContainsAny(string(v), ".eE"):
			got = "a number with a fraction or an exponent"
		default:
			got = "a number outside the 64-bit range"
		}
	default:
		got = skippedText(body, path)
		if got == "a string" && want == kindString {
			got = "a string that is not valid Unicode"
		}
	}

	return "expected " + string(want) + ", got " + got
}

// skippedText names the type of a value eventjson checked but did not read,
// by the first byte of its text in body: [ is an array, { an object and
// anything else a string. eventjson reads a body of any depth, so this walks
// the bytes itself; encoding/json would fail on the parents of a body nested
// deeper than 10 000 levels and name nothing. body has passed eventjson.Read.
// A key that is repeated is the last one, as encoding/json takes it; that
// and a key that is missing are not reached from readWebhookFields, which
// refuses both before it names a type.
func skippedText(body []byte, path []string) string {
	raw := body
	for _, key := range path {
		var ok bool
		if raw, ok = lastMember(raw, key); !ok {
			return "a value of another kind" // a parent that is not an object
		}
	}
	switch raw = bytes.TrimLeft(raw, jsonSpace); {
	case bytes.HasPrefix(raw, []byte("[")):
		return "an array"
	case bytes.HasPrefix(raw, []byte("{")):
		return "an object"
	default:
		return "a string"
	}
}

// jsonSpace is the white space of RFC 8259.
const jsonSpace = " \t\r\n"

// lastMember returns the text of the value of the last member named key in
// the object that raw holds; nil when there is none. ok is false when raw is
// not an object; null is an empty one, as encoding/json reads it. A member's
// value is stepped over, not read, by a loop with no stack, so no depth makes
// it fail. It trusts the grammar eventjson has checked and only keeps clear of
// panics and endless loops on a text that breaks it.
func lastMember(raw []byte, key string) (value []byte, ok bool) {
	raw = bytes.Trim(raw, jsonSpace)
	if string(raw) == "null" {
		return nil, true
	}
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	i := skipSpace(raw, 1)
	if i < len(raw) && raw[i] == '}' {
		return nil, true
	}
	for {
		if i >= len(raw) || raw[i] != '"' {
			return nil, false
		}
		end := endOfString(raw, i)
		if end < 0 {
			return nil, false
		}
		var name string
		if json.Unmarshal(raw[i:end], &name) != nil {
			return nil, false
		}
		if i = skipSpace(raw, end); i >= len(raw) || raw[i] != ':' {
			return nil, false
		}
		i = skipSpace(raw, i+1)
		if end = endOfValue(raw, i); end < 0 {
			return nil, false
		}
		if name == key {
			value = raw[i:end]
		}
		if i = skipSpace(raw, end); i >= len(raw) {
			return nil, false
		}
		switch raw[i] {
		case ',':
			i = skipSpace(raw, i+1)
		case '}':
			return value, true
		default:
			return nil, false
		}
	}
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && strings.IndexByte(jsonSpace, b[i]) >= 0 {
		i++
	}

	return i
}

// endOfString returns the index after the string that starts at b[i], or -1
// when it has no end.
func endOfString(b []byte, i int) int {
	for i++; i < len(b); i++ {
		switch b[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}

	return -1
}

// endOfValue returns the index after the value that starts at b[i], or -1
// when a string in it has no end. A number or a literal ends at white space,
// a comma or a closing bracket; an object or an array, at the bracket that
// closes it. A text that stops before that ends the value at its end.
func endOfValue(b []byte, i int) int {
	depth := 0
	for ; i < len(b); i++ {
		switch b[i] {
		case '"':
			end := endOfString(b, i)
			if end < 0 {
				return -1
			}
			i = end - 1
		case '{', '[':
			depth++
		case '}', ']':
			if depth == 0 {
				return i
			}
			if depth--; depth == 0 {
				return i + 1
			}
		case ',', ' ', '\t', '\r', '\n':
			if depth == 0 {
				return i
			}
		}
	}

	return len(b)
}

// The seconds that are a time in monobank-rs: the years -9999 to 9999.
const (
	minWebhookTime = -377705023201
	maxWebhookTime = 253402207200
)

func webhookTime(v any) (epoch.Seconds, bool) {
	n, _ := v.(json.Number)
	seconds, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil || seconds < minWebhookTime || seconds > maxWebhookTime {
		return epoch.Seconds{}, false
	}

	return epoch.NewSeconds(time.Unix(seconds, 0)), true
}

// maxAmountExponent is the largest exponent of an amount, as in monobank-rs.
// No payment needs more.
const maxAmountExponent = 64

func amountInRange(number string) bool {
	at := strings.IndexAny(number, "eE")
	if at < 0 {
		return true
	}
	exponent := clampedExponent(number[at+1:])

	return -maxAmountExponent <= exponent && exponent <= maxAmountExponent
}
