package undoc_test

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// markers are values a real body carries: an IBAN, a name in Cyrillic,
// amounts, a comment, a card mask, an account id and a name of Latin
// letters (as monobank's docs give ids), a reference and a host.
var markers = []string{
	"UA213223130000026007233566001",
	"Петренко Іван",
	"987654321",
	"4567890123",
	"leak-comment-7f3a",
	"537541******1234",
	"kKGVoZuHWzqVoZuH",
	"IvanPetrenko",
	"order-987654321",
	"leak.example.com",
}

// leaky is a value with the markers as keys and as values at every
// level down to depth, in objects, arrays and maps, next to the keys the
// models know, with values of the wrong type where the models expect
// others.
func leaky(depth int) any {
	if depth == 0 {
		return markers[depth%len(markers)]
	}
	obj := map[string]any{}
	for i, m := range markers {
		obj[m] = []any{markers[(i+1)%len(markers)], leaky(depth - 1)}
	}
	obj["name"] = markers[1]
	obj["clientId"] = markers[6]
	obj["accounts"] = []any{
		map[string]any{"id": markers[6], "type": markers[7], "balance": 987654321, "iban": markers[0], markers[7]: markers[2]},
		map[string]any{"id": leaky(depth - 1), "balance": "4567890123", "currencyCode": 4567890123.5},
	}
	obj["metadata"] = map[string]any{markers[7]: markers[0], markers[1]: leaky(depth - 1)}
	obj["data"] = map[string]any{"account": markers[6], "statementItem": map[string]any{
		"id": markers[5], "amount": 987654321.5, "comment": markers[4], "counterIban": markers[0], markers[1]: markers[3],
	}}

	return obj
}

func leakyBodies(t *testing.T) []string {
	t.Helper()
	deep, err := json.Marshal(leaky(2))
	require.NoError(t, err)
	nested := strings.Repeat(`{"`+markers[7]+`":[`, 40) + `"` + markers[0] + `"` + strings.Repeat(`]}`, 40)
	m := markers

	return []string{
		string(deep),
		nested,
		fmt.Sprintf(`[{"id":%q,"amount":%s.5,"comment":%q,"counterIban":%q,%q:%q}]`, m[6], m[2], m[4], m[0], m[7], m[1]),
		fmt.Sprintf(`[{"id":%q,"amount":%s%s%s,"time":%q}]`, m[6], m[2], m[3], m[2], m[3]),
		fmt.Sprintf(`{"type":%q,"data":{"account":%q,"statementItem":{"amount":%q,"comment":%q}}}`, m[7], m[0], m[2], m[4]),
		fmt.Sprintf(`{"accounts":{%q:{"type":%q}},"clientId":[%q,%s]}`, m[6], m[7], m[1], m[3]),
		fmt.Sprintf(`%s %s {"a":`, m[1], m[0]),
		fmt.Sprintf(`[%q,%s,{%q:%q}]`, m[0], m[2], m[1], m[5]),
		fmt.Sprintf(`{"amount":%s,"ccy":%q,"merchantPaymInfo":{"reference":%q,"destination":%q},"metadata":{%q:%q}}`,
			m[2], m[3], m[8], m[1], m[7], m[0]),
	}
}

var leakyRoots = []reflect.Type{
	reflect.TypeFor[clientInfo](), reflect.TypeFor[[]statementItem](), reflect.TypeFor[event](),
	reflect.TypeFor[invoiceRequest](), nil,
}

// leakyReports builds a report of every kind, at an endpoint and at a
// webhook, for every body and root type, with markers in the headers,
// the query and the request body too.
func leakyReports(t *testing.T) []*undoc.Report {
	t.Helper()
	r := registry()
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	field := undoc.NewFieldHit(undoc.PathOf("accounts", "[]"), undoc.String)
	h := header("Content-Type", "application/json; name="+markers[7], "X-"+markers[7], markers[0],
		"Server", markers[9], "Set-Cookie", markers[6])
	q := url.Values{markers[7]: {markers[0]}, "invoiceId": {markers[6]}}
	var out []*undoc.Report
	for _, body := range leakyBodies(t) {
		for _, root := range leakyRoots {
			for _, where := range []undoc.Where{whereClientInfo, undoc.WebhookStatement} {
				s := undoc.SeenParts{
					Client: undoc.ClientAcquiring, Options: undoc.OptRetry, Attempt: 1, Status: 200, Answer: 200,
					Query: q, Header: h, BodyType: root, Body: []byte(body),
					RequestType: reflect.TypeFor[invoiceRequest](), RequestBody: []byte(body),
				}
				action := undoc.ReturnedDecodeError
				if where == undoc.WebhookStatement {
					action = undoc.Answered200ToOnUnparsed
				}
				out = append(out,
					r.Build(testEnv, undoc.Unparsed, where, action, s, nil, nil),
					r.Build(testEnv, undoc.UnexpectedStatus, where, undoc.ReturnedAPIError, s, nil, nil),
					r.Build(testEnv, undoc.UnknownValue, where, undoc.DecodedAsUnknown, s, &hit, nil),
					r.Build(testEnv, undoc.NewField, where, undoc.DecodedAsUnknown, s, nil, &field),
				)
				if root == leakyRoots[0] {
					// The exported builders, with the real build and day.
					out = append(out, r.Unparsed(where, action, s.Seen()), r.UnexpectedStatus(where, undoc.ReturnedAPIError, s.Seen()))
				}
			}
		}
	}

	return out
}

// hexMarkers are each marker's bytes in hex, lower and upper case, for
// the same index as markers. fmt's %x and %X print strings that way, so if
// Format is ever missing from a type holding these values they show up in
// hex rather than as text.
var hexMarkers = func() [][2]string {
	out := make([][2]string, len(markers))
	for i, m := range markers {
		lower := hex.EncodeToString([]byte(m))
		out[i] = [2]string{lower, strings.ToUpper(lower)}
	}

	return out
}()

// pointerAddress matches an address that fmt prints for a pointer (%v, %p).
// Any run of digits is valid hex, so a part of a marker such as 98765 can
// occur inside one by chance. %d, %x and %X print an address alone in
// braces, without 0x. At least 6 digits: the addresses here have more, and
// the partial markers at most 5, so a leak of one of them, even as
// "0x45678", is not cut out.
var pointerAddress = regexp.MustCompile(`0x[0-9a-f]{6,}|\{[0-9a-fA-F]{6,}\}`)

// noTime drops the time of a log record. The JSON handler of slog writes
// it down to nanoseconds, whose digits may hold 45678 or 98765 by chance;
// the text handler writes only milliseconds.
var noTime = &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}}

func assertNoMarker(t *testing.T, where, text string) {
	t.Helper()
	unescaped, err := url.QueryUnescape(text)
	if err != nil {
		unescaped = text
	}
	// Plain loops: this runs some hundred thousand times.
	for i, m := range markers {
		if strings.Contains(text, m) || strings.Contains(unescaped, m) || strings.Contains(text, url.QueryEscape(m)) {
			t.Errorf("%s holds %q: %s", where, m, text)
		}
		lower, upper := hexMarkers[i][0], hexMarkers[i][1]
		if strings.Contains(text, lower) || strings.Contains(text, upper) ||
			strings.Contains(unescaped, lower) || strings.Contains(unescaped, upper) {
			t.Errorf("%s holds hex of %q: %s", where, m, text)
		}
	}
	// Each digit run of an amount, even in part, and parts of the others.
	// Addresses are cut out first: a part may sit in one without a leak.
	// The full markers above are checked on the raw text, addresses included.
	noAddresses := pointerAddress.ReplaceAllString(unescaped, "0x")
	for _, m := range []string{"98765", "45678", "7f3a", "Петр", "Ivan", "kKGV", "UA21"} {
		if strings.Contains(noAddresses, m) {
			t.Errorf("%s holds %q: %s", where, m, text)
		}
	}
}

// No value from a body, a header or the query reaches any output of a
// report: the payload, the link, the warn, the log
// attributes or fmt.
func TestReport_NoValueFromTheInput(t *testing.T) {
	reps := leakyReports(t)
	require.NotEmpty(t, reps)
	for _, rep := range reps {
		assertNoMarker(t, "payload", string(rep.JSON()))
		assertNoMarker(t, "link", rep.IssueURL())
		assertNoMarker(t, "warn", rep.Warn())
		assertNoMarker(t, "reason", rep.Reason())
		assertNoMarker(t, "title", rep.Title())
		// The signature is a hash of payload fields checked above.
		assert.Regexp(t, `^[0-9a-f]{64}$`, rep.Signature())
		var b strings.Builder
		slog.New(slog.NewTextHandler(&b, nil)).LogAttrs(t.Context(), slog.LevelWarn, undoc.WarnMessage, rep.LogAttrs()...)
		assertNoMarker(t, "slog", b.String())
		assertNoMarker(t, "fmt", fmt.Sprintf("%v %+v %#v", rep, rep, rep))
	}
}

// An enum value is shown only when it is a plain short word; the
// markers that are not are "?".
func TestReport_EnumValueRule(t *testing.T) {
	r := registry()
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}
	for _, m := range append(markers, "", "a b", "new-card", strings.Repeat("a", 33), "card12345", "Карта") {
		if undoc.EnumValueShown(m) {
			continue
		}
		hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), m)
		rep := r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil)
		require.NoError(t, rep.Validate(vocab), m)
		assert.Contains(t, string(rep.JSON()), `"got":{"class":"`, m)
		assert.Contains(t, rep.Reason(), "accounts[].type was a value, which", m)
		if m != "" {
			assert.NotContains(t, rep.IssueURL(), url.QueryEscape(m), m)
		}
	}
	for _, v := range []string{"newCard", "fop", "eAid", "UAH_2", "card1234", strings.Repeat("a", 32)} {
		assert.True(t, undoc.EnumValueShown(v), v)
		// Shown in the local link, never in the payload.
		hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), v)
		rep := r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil)
		require.NoError(t, rep.Validate(vocab), v)
		assert.NotContains(t, string(rep.JSON()), `"`+v+`"`, v)
		assert.Contains(t, rep.IssueURL(), url.QueryEscape(`"value":"`+v+`"`), v)
		assert.Contains(t, rep.Reason(), `"`+v+`"`, v)
	}
	for _, v := range []string{"card12345", "12345", "a.b", "a-b", "ї", "a b", "", strings.Repeat("a", 33)} {
		assert.False(t, undoc.EnumValueShown(v), v)
	}
}

// Two bodies with the same structure and other values, other unknown
// keys and other map keys give the same report, byte for byte.
func TestReport_SameStructureSameOutput(t *testing.T) {
	r := registry()
	bodies := [2]string{
		`{"clientId":"a","name":"Іван","accounts":[{"id":"1","type":"black","balance":5,"Петро":"x"},` +
			`{"id":"2","type":"white","balance":"oops","iban":"UA1"}],"x1":{"k":[1,2]}}`,
		`{"clientId":"bbbbbbbbbb","name":"Petro","accounts":[{"id":"zz","type":"newCard","balance":987654321,"y":"q"},` +
			`{"id":"3","type":"black","balance":"other","iban":"UA2"}],"other":{"m":[7]}}`,
	}
	reqs := [2]string{
		`{"amount":1,"ccy":980,"merchantPaymInfo":{"reference":"a"},"metadata":{"k1":"v1"}}`,
		`{"amount":2,"ccy":840,"merchantPaymInfo":{"reference":"b"},"metadata":{"another":"v2"}}`,
	}
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	field := undoc.NewFieldHit(undoc.PathOf("accounts", "[]"), undoc.String)
	var outs [2][]string
	for i := range 2 {
		s := undoc.SeenParts{
			Client: undoc.ClientPersonal, Attempt: 1, Status: 200,
			Header:      header("Content-Type", "application/json", "X-Custom-"+fmt.Sprint(i), "v"+fmt.Sprint(i)),
			Query:       url.Values{"from": {fmt.Sprint(i)}},
			RequestType: reflect.TypeFor[invoiceRequest](), RequestBody: []byte(reqs[i]),
			BodyType: reflect.TypeFor[clientInfo](), Body: []byte(bodies[i]),
		}
		for _, rep := range []*undoc.Report{
			r.Build(testEnv, undoc.Unparsed, whereClientInfo, undoc.ReturnedDecodeError, s, nil, nil),
			r.Build(testEnv, undoc.UnexpectedStatus, whereClientInfo, undoc.ReturnedAPIError, s, nil, nil),
			r.Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil),
			r.Build(testEnv, undoc.NewField, whereClientInfo, undoc.DecodedAsUnknown, s, nil, &field),
		} {
			require.NoError(t, rep.Validate(vocab))
			outs[i] = append(outs[i], string(rep.JSON()), rep.Signature(), rep.IssueURL(), rep.Warn())
		}
	}
	assert.Equal(t, outs[0], outs[1])
	assert.Contains(t, outs[0][0], `"expected":{"path":"accounts[].balance","type":"integer"},"got":{"type":"string"}`)
}

// Seen holds the raw request and response; its log and fmt views show
// only names, counts and sizes.
func TestSeen_Masked(t *testing.T) {
	for _, body := range leakyBodies(t) {
		s := undoc.SeenParts{
			Client: undoc.ClientAcquiring, Options: undoc.OptRetry, Attempt: 2, Status: 409,
			Query:       url.Values{markers[7]: {markers[0]}},
			Header:      header("X-"+markers[7], markers[1], "Server", markers[9]),
			RequestType: reflect.TypeFor[invoiceRequest](), RequestBody: []byte(body),
			BodyType: reflect.TypeFor[clientInfo](), Body: []byte(body),
		}
		assertNoMarker(t, "fmt", fmt.Sprintf("%v %+v %#v %s %q %x", s, s, s, s, s, s))
		assertNoMarker(t, "fmt pointer", fmt.Sprintf("%v %+v %#v", &s, &s, &s))
		var b strings.Builder
		slog.New(slog.NewTextHandler(&b, nil)).Info("x", "seen", s)
		slog.New(slog.NewJSONHandler(&b, noTime)).Info("x", slog.Any("seen", s))
		assertNoMarker(t, "slog", b.String())
		assert.Contains(t, b.String(), "bodyBytes")

		seen := s.Seen()
		type holder struct {
			Seen undoc.Seen
			seen undoc.Seen
		}
		h := holder{Seen: seen, seen: seen}
		// SeenParts masks itself only where fmt can call its methods: in an
		// exported field, never stored in an unexported one.
		type parts struct{ Parts undoc.SeenParts }
		p := parts{s}
		var out string
		for _, v := range []any{seen, h, &h, struct{ h holder }{h}, struct{ h *holder }{&h}, &s, &p} {
			out += sprintVerbs(v, allVerbs...)
		}
		// Under %p fmt prints a struct value without calling any Format
		// inside it, so only Seen, whose parts sit behind a func, holds
		// there; SeenParts is checked with the other verbs.
		for _, v := range []any{s, p} {
			out += sprintVerbs(v, slices.DeleteFunc(slices.Clone(allVerbs), func(v string) bool { return v == "%p" })...)
		}
		for _, v := range []any{seen, s, h, &h} {
			j, err := json.Marshal(v)
			require.NoError(t, err)
			out += string(j)
		}
		b.Reset()
		slog.New(slog.NewJSONHandler(&b, noTime)).Info("x", slog.Any("h", h), slog.Any("seen", seen))
		slog.New(slog.NewTextHandler(&b, nil)).Info("x", "h", h, "seen", seen)
		out += b.String()
		assertNoMarker(t, "opaque Seen", out)
		assert.Contains(t, out, `"bodyBytes":`)
	}

	var zero undoc.Seen
	j, err := json.Marshal(zero)
	require.NoError(t, err)
	assert.Contains(t, string(j), `"bodyBytes":0`)
	assert.Contains(t, fmt.Sprint(zero), "bodyBytes:0")
}

// allVerbs are fmt's verbs: a value fmt follows under one verb only is
// still caught.
var allVerbs = []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%p", "%t", "%c", "%b", "%o", "%e", "%U"}

func sprintVerbs(v any, verbs ...string) string {
	var b strings.Builder
	for _, verb := range verbs {
		fmt.Fprintf(&b, verb+" ", v)
	}

	return b.String()
}
