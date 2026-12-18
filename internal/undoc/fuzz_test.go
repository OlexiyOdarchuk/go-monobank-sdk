package undoc_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// fuzzRoots are model types a report may be about, the SDK's own among
// them.
var fuzzRoots = []reflect.Type{
	reflect.TypeFor[webhook.Response](),
	reflect.TypeFor[[]bank.Transaction](),
	reflect.TypeFor[bank.ClientInfo](),
	reflect.TypeFor[acquiring.InvoiceStatusResponse](),
	reflect.TypeFor[installment.OrderStateInfo](),
	reflect.TypeFor[clientInfo](),
	reflect.TypeFor[invoiceRequest](),
	reflect.TypeFor[tree](),
	reflect.TypeFor[map[string]any](),
	reflect.TypeFor[json.RawMessage](),
}

func fuzzRegistry() *undoc.Registry {
	r := registry()
	r.Keys(reflect.TypeFor[bank.Transaction](), reflect.TypeFor[bank.Transaction]())
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)

	return r
}

// reasonWords are the words the reason sentence is made of, besides the
// where, the path, the status and an enum value.
var reasonWords = strings.Fields(`delivered an event answered and the body was a value which SDK does not know is
	JSON can read where expects status or error expect had field holding string number integer boolean null
	object array of another kind with fraction exponent out range decoded as unknown returned decode API passed
	to OnUnparsed OnUnknownType raw OnRequest 200 400 500`)

// FuzzReport builds a report of a random kind from a random body
// against a random model. Every string in the payload and in the link's
// shape belongs to the closed vocabulary; the reason is made of fixed
// words and the report's own tokens; the report validates unless the
// body gave it no type to report.
func FuzzReport(f *testing.F) {
	f.Add([]byte(clientInfoBody), uint8(2), uint8(0), uint16(200), "newCard", "X-Request-Id")
	f.Add([]byte(`{"type":"StatementItem","data":{"statementItem":{"amount":"x"}}}`), uint8(0), uint8(1), uint16(0), "", "")
	f.Add([]byte(`[{"amount":1.5,"Петро":{"k":[1,null]}}]`), uint8(1), uint8(1), uint16(200), "a b", "Content-Type")
	f.Add([]byte(`{"errCode":"x"}`), uint8(3), uint8(2), uint16(409), "UA21", "X-Rate-Limit-Remaining")
	f.Add([]byte(`not json`), uint8(9), uint8(3), uint16(500), "IvanPetrenko", "Retry-After")
	f.Add([]byte(`{"dict":{"a":{"children":[{"own":{}}]}}}`), uint8(7), uint8(3), uint16(201), "x", "Server")
	f.Add([]byte(`[{"q":1}]}`), uint8(0x87), uint8(1), uint16(200), "x", "")

	r := fuzzRegistry()
	fuzzVocab := undoc.Vocab{Where: allowed, Names: r.NamesOf(append(fuzzRoots, reflect.TypeFor[clientInfo]())...)}
	f.Fuzz(func(t *testing.T, body []byte, root, kind uint8, status uint16, value, hdr string) {
		rt := fuzzRoots[int(root)%len(fuzzRoots)]
		if root&0x80 != 0 {
			// Longer than the shape writer reads, cut inside a value.
			body = append([]byte(`{"name":"`+strings.Repeat("a", undoc.MaxScan)+`","x":`), body...)
		}
		k := undoc.Kind(kind%4 + 1)
		where, action := whereClientInfo, undoc.ReturnedDecodeError
		if status%3 == 0 && k != undoc.UnexpectedStatus {
			where, action = undoc.WebhookStatement, undoc.Answered200ToOnUnparsed
		}
		if k == undoc.UnknownValue || k == undoc.NewField {
			action = undoc.DecodedAsUnknown
		} else if k == undoc.UnexpectedStatus && where != undoc.WebhookStatement {
			action = undoc.ReturnedAPIError
		}
		s := undoc.Seen{
			Client: undoc.ClientPersonal, Options: undoc.Options(status), Attempt: 1,
			Query:       url.Values{value: {value}, "from": {value}},
			Header:      http.Header{hdr: {value}, "Content-Type": {value}},
			RequestType: rt, RequestBody: body,
			Status: 100 + int(status)%500, Answer: 200,
			BodyType: rt, Body: body,
		}
		hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), value)
		field := undoc.NewFieldHit(undoc.PathOf("accounts", "[]"), undoc.Object)
		var rep *undoc.Report
		switch k {
		case undoc.Unparsed:
			rep = r.Build(testEnv, k, where, action, s, nil, nil)
		case undoc.UnexpectedStatus:
			rep = r.Build(testEnv, k, where, action, s, nil, nil)
		case undoc.UnknownValue:
			rep = r.Build(testEnv, k, where, action, s, &hit, nil)
		default:
			rep = r.Build(testEnv, k, where, action, s, nil, &field)
		}

		names := map[string]bool{"?": true, "accounts": true, "type": true}
		for _, n := range r.Names(rt).List() {
			names[n] = true
		}
		vocab := map[string]bool{
			where.String(): true, "go-monobank-sdk 2.4.0": true, testEnv.Date: true,
		}
		for _, v := range undoc.Vocabulary() {
			vocab[v] = true
		}
		ok := func(str string, isValue bool) bool {
			if vocab[str] || names[strings.ToLower(str)] {
				return true
			}
			if _, t := undoc.ParseTypes(str); t {
				return true
			}

			return pathOfNames(str, names)
		}

		payload := rep.JSON()
		if len(payload) > undoc.MaxPayload {
			t.Fatalf("payload of %d bytes", len(payload))
		}
		if bad := strangers(t, payload, ok); len(bad) > 0 {
			t.Fatalf("payload holds %q: %s", bad, payload)
		}
		// The local link may show the enum value when it is a plain word.
		okLink := func(str string, isValue bool) bool {
			return ok(str, isValue) || !isValue && str == "value" ||
				isValue && str == hit.Value() && (str == "?" || undoc.EnumValueShown(str))
		}
		if err := rep.Validate(fuzzVocab); err != nil {
			// Dropped by design: no type to report, or an integer out of
			// range, whose expected and got types are the same.
			exp, got := rep.Types()
			if exp != 0 && got != 0 && exp != got {
				t.Fatalf("a report with types does not validate: %v: %s", err, payload)
			}
		}

		link := rep.IssueURL()
		if len(link) > undoc.MaxIssueURL {
			t.Fatalf("link of %d bytes", len(link))
		}
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if sh := q.Get("shape"); sh != "" {
			if bad := strangers(t, []byte(sh), okLink); len(bad) > 0 {
				t.Fatalf("link's shape holds %q: %s", bad, sh)
			}
		}
		if q.Get("reason") != rep.Reason() || !strings.Contains(rep.Warn(), rep.Reason()) {
			t.Fatal("the link or the warn has another reason")
		}
		tokens := map[string]bool{strconv.Itoa(s.Status): true, hit.Value(): true}
		for _, w := range strings.Fields(where.String()) {
			tokens[w] = true
		}
		for _, w := range reasonWords {
			tokens[w] = true
		}
		for _, w := range strings.Fields(rep.Reason()) {
			w = strings.Trim(w, `.,;"`)
			if !tokens[w] && !pathOfNames(w, names) && w != "" {
				t.Fatalf("reason holds %q: %s", w, rep.Reason())
			}
		}
	})
}

// pathOfNames reports whether s is a field path of the given names.
func pathOfNames(s string, names map[string]bool) bool {
	if s == "" {
		return true
	}
	for part := range strings.SplitSeq(s, ".") {
		part = strings.ReplaceAll(part, "[]", "")
		if part != "" && !names[strings.ToLower(part)] {
			return false
		}
	}

	return true
}

// strangers lists the strings, keys and values, in the JSON doc that ok
// refuses.
func strangers(t *testing.T, doc []byte, ok func(string, bool) bool) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(doc))
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("not JSON: %v: %s", err, doc)
	}
	var bad []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			if !ok(x, true) {
				bad = append(bad, x)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for k, e := range x {
				if !ok(k, false) {
					bad = append(bad, k)
				}
				walk(e)
			}
		}
	}
	walk(v)
	slices.Sort(bad)

	return bad
}

// sdkModels are the SDK's own response models in these tests; the
// endpoint table brings the full list.
var sdkModels = []reflect.Type{
	reflect.TypeFor[webhook.Response](),
	reflect.TypeFor[bank.ClientInfo](),
	reflect.TypeFor[[]bank.Transaction](),
	reflect.TypeFor[acquiring.InvoiceStatusResponse](),
	reflect.TypeFor[installment.OrderStateInfo](),
}

// untaggedOK are exported fields of the SDK's models that are left
// without a json tag on purpose: the decoder fills them by other means.
var untaggedOK = map[string]bool{
	// money.Money reads a bare integer through its own UnmarshalJSON.
	"money.Money.Minor": true,
	"money.Money.Code":  true,
}

// Every exported field of the SDK's models has a json tag, so the
// allowlist, which is built from tags, names every key the SDK reads.
func TestModelFieldsAreTagged(t *testing.T) {
	const module = "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array ||
			typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] || !strings.HasPrefix(typ.PkgPath(), module) {
			return
		}
		seen[typ] = true
		for i := range typ.NumField() {
			f := typ.Field(i)
			if !f.IsExported() {
				continue
			}
			if _, ok := f.Tag.Lookup("json"); !ok && !f.Anonymous && !untaggedOK[typ.String()+"."+f.Name] {
				t.Errorf("%s.%s has no json tag: tag it, or list it in untaggedOK", typ, f.Name)
			}
			walk(f.Type)
		}
	}
	for _, m := range sdkModels {
		walk(m)
	}
	assert.Greater(t, len(seen), 5)
}
