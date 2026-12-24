package webhook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

func TestUnparsedReason(t *testing.T) {
	const fraction = "data.statementItem.amount: expected an integer, got a number with a fraction or an exponent"
	item := func(fields string) string {
		return `{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"x",` + fields + `}}}`
	}
	for body, want := range map[string]string{
		`not json`:                "the body is not JSON",
		`{"type":"StatementItem"`: "the body is not JSON",
		``:                        "the body is not JSON",
		strings.Repeat(`[`, 10001) + strings.Repeat(`]`, 10001): "the body is nested deeper than the decoder reads",
		`[1,2]`:                               "body: expected an object, got an array",
		`"text"`:                              "body: expected an object, got a string",
		`{"type":5,"data":{}}`:                "type: expected a string, got a number",
		`{"type":"StatementItem","data":"x"}`: "data: expected an object, got a string",
		`{"type":"StatementItem","data":{"account":7}}`:        "data.account: expected a string, got a number",
		`{"type":"StatementItem","data":{"statementItem":[]}}`: "data.statementItem: expected an object, got an array",
		item(`"amount":"-100"`):                                "data.statementItem.amount: expected an integer, got a string",
		item(`"amount":1.5`):                                   fraction,
		item(`"amount":1e400`):                                 fraction,
		item(`"mcc":98765432198765`):                           "data.statementItem.mcc: expected an integer, got an integer out of range",
		item(`"time":"1554466347"`):                            "data.statementItem.time: expected an integer, got a string",
		item(`"hold":"no"`):                                    "data.statementItem.hold: expected a boolean, got a string",
		item(`"currencyCode":{}`):                              "data.statementItem.currencyCode: expected an integer, got an object",
		item(`"id":true`):                                      "data.statementItem.id: expected a string, got a boolean",
		// The decoder matches keys regardless of case, and the last of
		// repeated keys wins.
		item(`"Amount":"x"`):            "data.statementItem.amount: expected an integer, got a string",
		item(`"amount":5,"amount":"x"`): "data.statementItem.amount: expected an integer, got a string",
		// The first broken field in the order of the SDK's fields.
		item(`"balance":"x","amount":"y"`): "data.statementItem.amount: expected an integer, got a string",
		// A null time is read as unset, so it is not the broken field.
		item(`"time":null,"amount":"y"`): "data.statementItem.amount: expected an integer, got a string",
	} {
		_, err := Parse([]byte(body))
		require.Error(t, err, body)
		require.NotErrorIs(t, err, ErrUnknownType, body)
		assert.Equal(t, want, unparsedReason([]byte(body)), "%.60s", body)
	}
}

// A body Parse accepts, or a null where an object is expected, has no
// mismatch; the reason then falls back to a fixed text.
func TestUnparsedReason_Fallback(t *testing.T) {
	assert.Equal(t, "the body could not be decoded", unparsedReason([]byte(`{"type":"StatementItem","data":null}`)))
}

func TestEventShape(t *testing.T) {
	body := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"x","amount":-1.5,"hold":true,` +
		`"comment":null,"Петро":1,"UA21":2,"list":[1,"a",{"k":false}],"type":"Inner","COUNTERIBAN":"x"}},"extra":[]}`
	shape, isJSON, cut := eventShape([]byte(body), maxIssueURL)
	assert.True(t, isJSON)
	assert.False(t, cut)
	assert.Equal(t, `{"type":"StatementItem","data":{"account":string,"statementItem":{"id":string,"amount":number,`+
		`"hold":boolean,"comment":null,"?":number,"?":number,"?":[number,string,{"?":boolean}],"type":string,`+
		`"COUNTERIBAN":string}},"?":[]}`,
		string(shape))

	for _, typ := range []string{`"UA213223130000026007233566001"`, `"Statement Item"`, `"Іван"`, `7`,
		`"kKGVoZuHWzqVoZuH"`, `"IvanPetrenko"`, `"statementitem"`} {
		got, _, _ := eventShape([]byte(`{"type":`+typ+`}`), maxIssueURL)
		assert.NotContains(t, string(got), strings.Trim(typ, `"`))
	}

	shape, isJSON, _ = eventShape([]byte(`{"a":`), maxIssueURL)
	assert.False(t, isJSON)
	assert.Empty(t, shape)

	shape, _, cut = eventShape([]byte(`[`+strings.Repeat(`1,`, 1000)+`1]`), 100)
	assert.True(t, cut)
	assert.Len(t, shape, 100)
}

// leakMarkers are values a real event carries: an IBAN, a name in
// Cyrillic, an amount and a balance, a comment, a card mask, an account
// id and a name of Latin letters (as monobank's docs give ids).
var leakMarkers = []string{
	"UA213223130000026007233566001",
	"Петренко Іван",
	"987654321",
	"4567890123",
	"leak-comment-7f3a",
	"537541******1234",
	"kKGVoZuHWzqVoZuH",
	"IvanPetrenko",
}

// leakyBodies puts the markers in every position: keys, values, nested
// objects, arrays, the type, and the values the decoder fails on (a
// number it quotes, a string epoch.Seconds' error would quote, a byte a
// syntax error would quote).
func leakyBodies() []string {
	iban, name, amount, balance, comment, card := leakMarkers[0], leakMarkers[1], leakMarkers[2],
		leakMarkers[3], leakMarkers[4], leakMarkers[5]
	id, latin := leakMarkers[6], leakMarkers[7]

	return []string{
		// The amount is a fraction: the decoder's error quotes it.
		fmt.Sprintf(`{"type":"StatementItem","data":{"account":%q,"statementItem":{"id":%q,"amount":%s.5,"balance":%s,`+
			`"comment":%q,"counterIban":%q,"counterName":%q,%q:%q,"x":[%q,{%q:[%s,%s]}]}}}`,
			iban, card, amount, balance, comment, iban, name, comment, name, card, iban, amount, balance),
		// A number too large for int64: the decoder's error quotes it.
		fmt.Sprintf(`{"type":"StatementItem","data":{"account":%q,"statementItem":{"amount":%s%s%s,"counterName":%q}}}`,
			iban, amount, balance, amount, name),
		// time as a string: epoch.Seconds' error quotes the value.
		fmt.Sprintf(`{"type":"StatementItem","data":{"statementItem":{"time":%q,"comment":%q}}}`, balance, comment),
		// The type is a value too (not a string, so the event is not of an
		// unknown type); data is broken.
		fmt.Sprintf(`{"type":[%q,%q],"data":{%q:%q,"account":[%q]}}`, iban, id, name, comment, card),
		// Keys only, Latin letters included: an account id and a name used
		// as keys.
		fmt.Sprintf(`{%q:1,"data":{%q:{%q:true},"accounts":{%q:{"balance":1}},"counterparties":{%q:"x"},`+
			`"statementItem":{%q:2,"amount":"x"}}}`, iban, name, comment, id, latin, card),
		fmt.Sprintf(`{"type":"StatementItem","data":{"account":%q,"statementItem":{"amount":1.5,%q:%q}}}`, id, latin, latin),
		// Not JSON: a syntax error quotes the byte it stopped at.
		fmt.Sprintf(`{"type":"StatementItem","data":{"account":%s}}`, comment),
		fmt.Sprintf(`%s %s`, name, iban),
		// Top level array.
		fmt.Sprintf(`[%q,%s,{%q:%q}]`, iban, amount, name, card),
	}
}

// partialMarkers are the digit runs of an amount, even in part, and the
// end of the comment marker.
var partialMarkers = []string{"98765", "45678", "7f3a"}

// leakedMarkers returns the markers found in text: whole, URL-escaped, or
// (for partialMarkers) in part.
func leakedMarkers(text string) []string {
	unescaped, err := url.QueryUnescape(text)
	if err != nil {
		unescaped = text
	}
	var found []string
	for _, m := range leakMarkers {
		if strings.Contains(text, m) || strings.Contains(unescaped, m) || strings.Contains(text, url.QueryEscape(m)) {
			found = append(found, m)
		}
	}
	for _, m := range partialMarkers {
		if strings.Contains(unescaped, m) {
			found = append(found, m)
		}
	}

	return found
}

// pointerAddress is the address of a typed pointer as %#v prints it inside
// a value: "(*errors.errorString)(0xc000012345)". It starts at the ")(" that
// ends the type, so a number written as 0x... anywhere else is not matched.
var pointerAddress = regexp.MustCompile(`\)\(0x[0-9a-f]+\)`)

// leakedMarkersInDump is leakedMarkers for the %#v output of an error, the
// one output that prints pointer addresses. A heap address changes from run
// to run, so a short marker made of hex digits ("98765", "7f3a") can stand
// in one by chance, and it is not a value from the body. The addresses are
// cut out once, before the search. No marker contains ")(0x", so the cut
// never removes or joins part of a marker.
func leakedMarkersInDump(dump string) []string {
	return leakedMarkers(pointerAddress.ReplaceAllString(dump, ")(0x)"))
}

func assertNoMarker(t *testing.T, where, text string) {
	t.Helper()
	assert.Empty(t, leakedMarkers(text), "%s: %q", where, text)
}

// assertNoMarkerInDump is assertNoMarker for a %#v output with addresses.
func assertNoMarkerInDump(t *testing.T, where, dump string) {
	t.Helper()
	assert.Empty(t, leakedMarkersInDump(dump), "%s: %q", where, dump)
}

// hexOnly reports whether s is made of hexadecimal digits alone, so it can
// be a piece of a pointer address.
func hexOnly(s string) bool { return strings.Trim(s, "0123456789abcdefABCDEF") == "" }

// A pointer address in the %#v output of an error is hexadecimal, and a
// heap address differs from run to run, so a marker made of hex digits can
// stand inside one by chance. That is not a value from the body.
func TestLeakedMarkersInDump_IgnoresAddresses(t *testing.T) {
	var hexMarkers []string
	for _, m := range append(slices.Clone(leakMarkers), partialMarkers...) {
		if hexOnly(m) {
			hexMarkers = append(hexMarkers, m)
		}
	}
	require.Len(t, hexMarkers, 5, "two amounts and three pieces of them; update this test when markers change")
	for _, m := range hexMarkers {
		for _, text := range []string{
			fmt.Sprintf("(*errors.errorString)(0xc0%s9)", m),
			fmt.Sprintf("(*errors.errorString)(0x%s)", m),
			fmt.Sprintf("&fmt.wrapError{msg:\"x\", err:(*json.UnmarshalTypeError)(0x5%s0)}", m),
			fmt.Sprintf("&errors.joinError{errs:[]error{(*errors.errorString)(0x1%s), (*errors.errorString)(0x2%s)}}", m, m),
		} {
			assert.Empty(t, leakedMarkersInDump(text), text)
		}
	}
	assert.Empty(t, leakedMarkersInDump(`err:(*errors.errorString)(0xc00007f3a1b0)`), "an address with 7f3a in it")
}

// The cut must not hide a value. The same markers outside an address,
// escaped, next to one, or after a bare 0x are still found, by the search
// of a dump as well as by the one that never cuts.
func TestLeakedMarkers_FindsValues(t *testing.T) {
	const address = "(*errors.errorString)(0xc000123456)"
	all := append(slices.Clone(leakMarkers), partialMarkers...)
	for _, m := range all {
		for name, text := range map[string]string{
			"alone":         m,
			"in text":       "reason: " + m + " here",
			"after addr":    address + " " + m,
			"before addr":   m + " " + address,
			"between addr":  address + m + address,
			"url escaped":   "reason=" + url.QueryEscape(m),
			"after 0x":      "0x" + m,
			"in parens":     "(0x" + m + ")",
			"after addr 0x": address + "0x" + m,
			"word, parens":  "word(0x" + m + ")",
		} {
			assert.Contains(t, leakedMarkers(text), m, "%s: %q", name, text)
			assert.Contains(t, leakedMarkersInDump(text), m, "%s, dump: %q", name, text)
		}
	}
	// Only a dump is cut: the plain search finds a marker even in an address.
	assert.Contains(t, leakedMarkers("(*errors.errorString)(0x987654321)"), "987654321")
}

func TestUnparsed_NoValueFromTheBody(t *testing.T) {
	var log errLog
	var got []*Unparsed
	quiet := newRelayHandler(t, Options{OnError: log.add})
	called := newRelayHandler(t, Options{
		OnError: log.add,
		OnUnparsed: func(_ context.Context, u *Unparsed) error {
			got = append(got, u)

			return errors.New("store down")
		},
	})
	quoted := 0
	for _, body := range leakyBodies() {
		_, err := Parse([]byte(body))
		require.Error(t, err, body)
		require.NotErrorIs(t, err, ErrUnknownType, body)
		for _, m := range leakMarkers[2:5] {
			if strings.Contains(err.Error(), m) {
				quoted++
			}
		}

		require.Equal(t, http.StatusOK, serve(quiet, freshPOST(t, body)), body)
		require.Equal(t, http.StatusInternalServerError, serve(called, freshPOST(t, body)), body)
		u := got[len(got)-1]
		require.Equal(t, body, string(u.Body))

		assertNoMarker(t, "reason", u.Reason)
		assertNoMarker(t, "message", u.Message())
		assertNoMarker(t, "report", u.Report())
		assertNoMarker(t, "link", u.IssueURL())
		assertNoMarker(t, "%v", fmt.Sprintf("%v %+v %#v %s", u, u, *u, u))
		var b strings.Builder
		slog.New(slog.NewTextHandler(&b, nil)).Info("x", "u", u)
		assertNoMarker(t, "slog", b.String())
	}
	assert.Positive(t, quoted, "the decoder's own errors quote values, so the reason must not use them")
	errs := log.all()
	require.NotEmpty(t, errs)
	for _, err := range errs {
		assertNoMarker(t, "OnError", err.Error())
		assertNoMarkerInDump(t, "OnError %+v", fmt.Sprintf("%+v %#v", err, err))
	}
}

func TestUnparsed_ReportAndLink(t *testing.T) {
	body := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"x","amount":"-100","hold":false}}}`
	u := newUnparsed([]byte(body))
	assert.Equal(t, "data.statementItem.amount: expected an integer, got a string", u.Reason)

	link, err := url.Parse(u.IssueURL())
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/new", link.Scheme+"://"+link.Host+link.Path)
	q := link.Query()
	assert.ElementsMatch(t, []string{"template", "title", "sdk", "platform", "kind", "where", "reason", "shape"}, keys(q))
	assert.Equal(t, "undocumented.yml", q.Get("template"))
	assert.Equal(t, "Undocumented behaviour: unparsed webhook:statement (data.statementItem.amount)", q.Get("title"))
	assert.Equal(t, "go-monobank-sdk (devel)", q.Get("sdk"))
	assert.Equal(t, runtime.GOOS+"/"+runtime.GOARCH+" "+runtime.Version(), q.Get("platform"))
	assert.Equal(t, "unparsed", q.Get("kind"))
	assert.Equal(t, "webhook:statement", q.Get("where"))
	assert.Equal(t, u.Reason, q.Get("reason"))
	shape := `{"type":"StatementItem","data":{"account":string,"statementItem":{"id":string,"amount":string,"hold":boolean}}}`
	assert.Equal(t, shape, q.Get("shape"))
	// Report holds each field, to paste by hand.
	for _, k := range []string{"title", "sdk", "platform", "kind", "where", "reason", "shape"} {
		assert.Contains(t, u.Report(), q.Get(k)+"\n", k)
	}
	assert.NotContains(t, u.Report(), "cut to fit")

	// The form the link opens has these fields.
	form, err := os.ReadFile("../.github/ISSUE_TEMPLATE/undocumented.yml")
	require.NoError(t, err)
	for _, id := range []string{"sdk", "platform", "kind", "where", "reason", "shape"} {
		assert.Contains(t, string(form), "    id: "+id+"\n", id)
	}
	assert.Contains(t, string(form), `labels: ["undocumented behaviour"]`)

	assert.Equal(t, ErrUnparsed.Error()+": "+u.Reason+
		".\nPlease report it so we can fix it (nothing is sent automatically):\n"+u.IssueURL(), u.Message())
	assert.ErrorIs(t, u.err(), ErrUnparsed)

	// Not JSON: only the length.
	nj := newUnparsed([]byte("<html>Петренко</html>"))
	assert.Contains(t, nj.Report(), fmt.Sprintf("Shape (every value replaced by its JSON type; keys the SDK knows, "+
		"and the value of \"type\" when it is a type the SDK knows, are kept; other keys are shown as \"?\"):\n"+
		"The body is not JSON the SDK can decode: %d bytes.\n", len(nj.Body)))
	assert.True(t, strings.Contains(nj.IssueURL(), "&title=Undocumented+behaviour%3A+unparsed+webhook%3Astatement&"),
		nj.IssueURL())

	// Built by hand, without Reason: worked out from Body.
	assert.Equal(t, u.Reason, Unparsed{Body: u.Body}.reason())

	// Built by hand with a huge reason: the link still fits.
	long := Unparsed{Body: []byte(body), Reason: strings.Repeat("ї", 100000)}
	assert.LessOrEqual(t, len(long.IssueURL()), 6<<10)
	lq, err := url.Parse(long.IssueURL())
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(lq.Query().Get("title")))

	// The title takes a path only when every key in it is one the SDK knows.
	for reason, want := range map[string]string{
		"data.statementItem.amount: expected an integer, got a string": " (data.statementItem.amount)",
		"body: expected an object, got an array":                       "",
		"the body is not JSON":                                         "",
		"IvanPetrenko.amount: expected an integer, got a string":       "",
		"data.kKGVoZuHWzqVoZuH: expected a string, got a number":       "",
	} {
		lu, err := url.Parse(Unparsed{Body: []byte(body), Reason: reason}.IssueURL())
		require.NoError(t, err)
		assert.Equal(t, "Undocumented behaviour: unparsed webhook:statement"+want, lu.Query().Get("title"), reason)
	}
}

func keys(q url.Values) []string {
	out := make([]string, 0, len(q))
	for k, v := range q {
		if len(v) == 1 {
			out = append(out, k)
		}
	}

	return out
}

// The report keeps exactly the JSON names of the SDK's types: a new field
// of Response, Data or bank.Transaction is kept without editing a list.
func TestKnownKeysAreTheSDKsJSONNames(t *testing.T) {
	want := map[string]struct{}{}
	for _, typ := range []reflect.Type{reflect.TypeFor[Response](), reflect.TypeFor[Data](), reflect.TypeFor[bank.Transaction]()} {
		for _, f := range reflect.VisibleFields(typ) {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name != "" && name != "-" {
				want[strings.ToLower(name)] = struct{}{}
			}
		}
	}
	assert.Equal(t, slices.Sorted(maps.Keys(want)), knownKeys().List())

	// internal/undoc follows pointers, slices, arrays and maps, so a nested
	// type added behind one is covered too; its tests check that.
	for _, k := range []string{"statementItem", "counterIban", "originalMcc", "type", "data", "account"} {
		assert.True(t, knownKey(k), k)
		assert.True(t, knownKey(strings.ToUpper(k)), k)
	}
	for _, k := range []string{"", "list", "kKGVoZuHWzqVoZuH", "\u212aey", "ıd"} {
		assert.False(t, knownKey(k), k)
	}
}

func TestUnparsed_LinkStaysUnder6KiB(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"type":"StatementItem","data":{"statementItem":{"amount":"x","list":[`)
	for i := range 20000 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"k":[1,"s",null]}`)
	}
	b.WriteString(`]}}}`)
	u := newUnparsed([]byte(b.String()))
	link := u.IssueURL()
	assert.LessOrEqual(t, len(link), 6<<10)
	assert.Greater(t, len(link), 5<<10, "the shape fills the room it has")
	parsed, err := url.Parse(link)
	require.NoError(t, err)
	shape := parsed.Query().Get("shape")
	assert.True(t, strings.HasSuffix(shape, " ... (cut to fit the link)"), shape[len(shape)-40:])
	assert.Contains(t, u.Report(), "\n"+shape+"\n")
}

func TestHandler_Unparsed(t *testing.T) {
	broken := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"tx","amount":"-100"}}}`

	t.Run("not JSON", func(t *testing.T) {
		var got *Unparsed
		h := newRelayHandler(t, Options{OnUnparsed: func(_ context.Context, u *Unparsed) error {
			got = u

			return nil
		}})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, "{oops")))
		require.NotNil(t, got)
		assert.Equal(t, "{oops", string(got.Body))
		assert.Equal(t, "the body is not JSON", got.Reason)
	})

	t.Run("a field of another type", func(t *testing.T) {
		var got *Unparsed
		h := newRelayHandler(t, Options{
			OnUnparsed: func(_ context.Context, u *Unparsed) error {
				got = u

				return nil
			},
			OnEvent: func(context.Context, *Response) error {
				t.Error("OnEvent called")

				return nil
			},
		})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, broken)))
		require.NotNil(t, got)
		assert.Equal(t, broken, string(got.Body))
		assert.Equal(t, "data.statementItem.amount: expected an integer, got a string", got.Reason)
	})

	t.Run("a null time is read, not unparsed", func(t *testing.T) {
		var got *Response
		h := newRelayHandler(t, Options{
			OnUnparsed: func(context.Context, *Unparsed) error {
				t.Error("OnUnparsed called")

				return nil
			},
			OnEvent: func(_ context.Context, r *Response) error {
				got = r

				return nil
			},
		})
		body := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"tx","time":null,"amount":-100}}}`
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, body)))
		require.NotNil(t, got)
		assert.Equal(t, "tx", got.Data.Transaction.ID)
		assert.True(t, got.Data.Transaction.Time.IsZero())
	})

	t.Run("the callback fails", func(t *testing.T) {
		var log errLog
		h := newRelayHandler(t, Options{
			OnError:    log.add,
			OnUnparsed: func(context.Context, *Unparsed) error { return errors.New("store down") },
		})
		assert.Equal(t, http.StatusInternalServerError, serve(h, freshPOST(t, broken)))
		errs := log.all()
		require.Len(t, errs, 1)
		assert.EqualError(t, errs[0], "OnUnparsed: store down")
	})

	t.Run("no callback", func(t *testing.T) {
		var log errLog
		h := newRelayHandler(t, Options{OnError: log.add})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, broken)))
		errs := log.all()
		require.Len(t, errs, 1)
		assert.ErrorIs(t, errs[0], ErrUnparsed)
		assert.Equal(t, newUnparsed([]byte(broken)).Message(), errs[0].Error())
		assert.True(t, strings.HasPrefix(errs[0].Error(),
			"monobank sent an event this SDK could not read: data.statementItem.amount: expected an integer, got a string.\n"+
				"Please report it so we can fix it (nothing is sent automatically):\n"+
				"https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/new?"), errs[0].Error())
	})

	t.Run("unsigned", func(t *testing.T) {
		h := newRelayHandler(t, Options{OnUnparsed: func(context.Context, *Unparsed) error {
			t.Error("OnUnparsed called")

			return nil
		}})
		r := freshPOST(t, broken)
		r.Header.Del("X-Sign")
		assert.Equal(t, http.StatusUnauthorized, serve(h, r))
		forged := signedPOST(broken, signWith(t, otherPrivKey(), broken+" "), "k1")
		assert.Equal(t, http.StatusUnauthorized, serve(h, forged))
	})

	t.Run("an unknown type is not unparsed", func(t *testing.T) {
		var unknown int
		h := newRelayHandler(t, Options{
			OnUnparsed: func(context.Context, *Unparsed) error {
				t.Error("OnUnparsed called")

				return nil
			},
			OnUnknownType: func(context.Context, []byte) { unknown++ },
		})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, `{"type":"NewKind","data":{"x":1}}`)))
		assert.Equal(t, 1, unknown)
	})

	t.Run("too old", func(t *testing.T) {
		var log errLog
		h := newRelayHandler(t, Options{
			MaxEventAge: time.Hour,
			OnError:     log.add,
			OnUnparsed: func(context.Context, *Unparsed) error {
				t.Error("OnUnparsed called")

				return nil
			},
		})
		old := fmt.Sprintf(`{"type":"StatementItem","data":{"statementItem":{"time":%d,"amount":1.5}}}`,
			time.Now().Add(-2*time.Hour).Unix())
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, old)))
		errs := log.all()
		require.Len(t, errs, 1)
		assert.ErrorIs(t, errs[0], ErrEventTooOld)
	})
}

// The callback runs on the handler's detached context: the bank hanging
// up does not cancel it, EventTimeout bounds it.
func TestHandler_UnparsedContext(t *testing.T) {
	type key struct{}
	var (
		deadline time.Time
		hasDL    bool
		value    any
		ctxErr   error
	)
	h := newRelayHandler(t, Options{
		EventTimeout: 7 * time.Second,
		OnUnparsed: func(ctx context.Context, _ *Unparsed) error {
			deadline, hasDL = ctx.Deadline()
			value = ctx.Value(key{})
			ctxErr = ctx.Err()

			return nil
		},
	})
	// A cancelled request cannot load the key lazily.
	require.NoError(t, h.Warm(context.Background()))
	reqCtx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "v"))
	cancel()
	start := time.Now()
	r := freshPOST(t, "{oops").WithContext(reqCtx)
	assert.Equal(t, http.StatusOK, serve(h, r))
	require.True(t, hasDL)
	assert.WithinDuration(t, start.Add(7*time.Second), deadline, 2*time.Second)
	assert.Equal(t, "v", value)
	assert.NoError(t, ctxErr, "the request's end does not cancel it")
}

// countingDeduper is a ContextDeduper that records the keys it is asked
// about.
type countingDeduper struct {
	mu   sync.Mutex
	keys []string
	d    *MemoryDeduper
}

func (c *countingDeduper) Has(_ context.Context, k string) (bool, error) {
	c.mu.Lock()
	c.keys = append(c.keys, k)
	c.mu.Unlock()

	return c.d.Has(k), nil
}

func (c *countingDeduper) Add(_ context.Context, k string) error {
	c.d.Add(k)

	return nil
}

func TestHandler_UnparsedDedupByBodyHash(t *testing.T) {
	broken := `{"type":"StatementItem","data":{"statementItem":{"id":"tx","amount":"x"}}}`
	other := `{"type":"StatementItem","data":{"statementItem":{"id":"tx","amount":"y"}}}`
	d := &countingDeduper{d: NewMemoryDeduper(16)}
	rl := &fakeRelay{}
	var calls int
	h := newRelayHandler(t, Options{
		Relay:        rl,
		DedupContext: d,
		OnUnparsed: func(context.Context, *Unparsed) error {
			calls++
			rl.note("unparsed")
			if calls == 1 {
				return errors.New("store down")
			}

			return nil
		},
	})
	assert.Equal(t, http.StatusInternalServerError, serve(h, freshPOST(t, broken)))
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, broken)), "the bank's retry is handled again")
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, broken)), "a duplicate")
	assert.Equal(t, 2, calls)
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, other)), "another body with the same id is another event")
	assert.Equal(t, 3, calls)

	d.mu.Lock()
	keys := append([]string(nil), d.keys...)
	d.mu.Unlock()
	require.Len(t, keys, 4)
	assert.Equal(t, unparsedKey([]byte(broken)), keys[0])
	assert.True(t, strings.HasPrefix(keys[0], "sha256:"))
	assert.Len(t, keys[0], len("sha256:")+64)
	assert.NotEqual(t, keys[0], keys[3])

	// The relay is given each delivery that is processed, once, before
	// the callback, never the duplicate; the relay's own record keeps the
	// retry from being sent to its targets twice.
	rl.mu.Lock()
	order := append([]string(nil), rl.order...)
	rl.mu.Unlock()
	assert.Equal(t, []string{"relay", "unparsed", "relay", "unparsed", "relay", "unparsed"}, order)
	for _, c := range rl.forwarded() {
		assert.Nil(t, c.Event)
	}
}

// An event of a type the SDK does not know may carry data of any shape:
// it goes to OnUnknownType, never to OnUnparsed.
func TestHandler_UnknownTypeWithAnotherDataShape(t *testing.T) {
	var unknown []string
	rl := &fakeRelay{}
	h := newRelayHandler(t, Options{
		Relay:         rl,
		OnUnknownType: func(_ context.Context, raw []byte) { unknown = append(unknown, string(raw)) },
		OnUnparsed: func(context.Context, *Unparsed) error {
			t.Error("OnUnparsed called")

			return nil
		},
	})
	body := `{"type":"AccountUpdate","data":{"account":{"id":"a","balance":1}}}`
	_, err := Parse([]byte(body))
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrUnknownType, "Parse fails on data before it looks at the type")
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, body)))
	assert.Equal(t, []string{body}, unknown)
	require.Len(t, rl.forwarded(), 1)

	// A type that is not one string is not a type: OnUnparsed gets it.
	var unparsed int
	h = newRelayHandler(t, Options{
		OnUnknownType: func(context.Context, []byte) { t.Error("OnUnknownType called") },
		OnUnparsed: func(context.Context, *Unparsed) error {
			unparsed++

			return nil
		},
	})
	for _, b := range []string{
		`{"type":5,"data":{"account":{}}}`,
		`{"type":"AccountUpdate","type":"X","data":{"account":{}}}`,
		`{"type":"StatementItem","data":{"account":{}}}`,
		`{"data":{"account":{}}}`,
	} {
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, b)), b)
	}
	assert.Equal(t, 4, unparsed)
}

// With Accounts, an unparsed event whose account can be read and is not
// listed is answered 200 without OnUnparsed; any other goes to
// OnUnparsed. The relay sees every one once.
func TestHandler_UnparsedAccounts(t *testing.T) {
	withAccount := func(account string) string {
		return `{"type":"StatementItem","data":{` + account + `"statementItem":{"id":"tx","amount":"-100"}}}`
	}
	cases := []struct {
		name, body string
		callback   bool
	}{
		{"another account", withAccount(`"account":"other",`), false},
		{"listed account", withAccount(`"account":"mine",`), true},
		{"number", withAccount(`"account":42,`), true},
		{"null", withAccount(`"account":null,`), true},
		{"lone surrogate", withAccount(`"account":"\ud800",`), true},
		{"invalid UTF-8", withAccount("\"account\":\"\xff\","), true},
		{"empty", withAccount(`"account":"",`), true},
		{"missing", withAccount(``), true},
		{"another case", withAccount(`"Account":"other",`), true},
		{"repeated", withAccount(`"account":"other","account":"other2",`), true},
		{"type not a string", `{"type":7,"data":{"account":"other","statementItem":{"amount":"x"}}}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log errLog
			var calls int
			rl := &fakeRelay{}
			h := newRelayHandler(t, Options{
				Relay:          rl,
				Accounts:       []string{"mine"},
				OnError:        log.add,
				OnOtherAccount: func(context.Context, *Response) { t.Error("OnOtherAccount called") },
				OnUnparsed: func(context.Context, *Unparsed) error {
					calls++

					return nil
				},
			})
			_, err := Parse([]byte(tc.body))
			require.Error(t, err)
			assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, tc.body)))
			assert.Len(t, rl.forwarded(), 1, "relayed once")
			if tc.callback {
				assert.Equal(t, 1, calls)
				assert.Empty(t, log.all())

				return
			}
			assert.Zero(t, calls)
			errs := log.all()
			require.Len(t, errs, 1)
			assert.ErrorIs(t, errs[0], ErrUnparsedOtherAccount)
			assert.NotErrorIs(t, errs[0], ErrUnparsed)
			assert.Equal(t, ErrUnparsedOtherAccount.Error()+": data.statementItem.amount: expected an integer, got a string",
				errs[0].Error())
			assert.NotContains(t, errs[0].Error(), "other")
		})
	}

	// Without Accounts every unparsed event reaches OnUnparsed.
	var calls int
	h := newRelayHandler(t, Options{OnUnparsed: func(context.Context, *Unparsed) error {
		calls++

		return nil
	}})
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, withAccount(`"account":"other",`))))
	assert.Equal(t, 1, calls)
}

// A skipped event is not recorded by the deduper: a handler that later
// lists its account, with the same store, still processes it.
func TestHandler_UnparsedOtherAccountIsNotRecorded(t *testing.T) {
	body := `{"type":"StatementItem","data":{"account":"other","statementItem":{"id":"tx","amount":"x"}}}`
	d := &countingDeduper{d: NewMemoryDeduper(16)}
	skip := newRelayHandler(t, Options{
		Accounts:     []string{"mine"},
		DedupContext: d,
		OnUnparsed: func(context.Context, *Unparsed) error {
			t.Error("OnUnparsed called")

			return nil
		},
	})
	assert.Equal(t, http.StatusOK, serve(skip, freshPOST(t, body)))
	d.mu.Lock()
	assert.Empty(t, d.keys, "the deduper is not consulted")
	d.mu.Unlock()
	assert.False(t, d.d.Has(unparsedKey([]byte(body))))

	var calls int
	later := newRelayHandler(t, Options{
		Accounts:     []string{"mine", "other"},
		DedupContext: d,
		OnUnparsed: func(context.Context, *Unparsed) error {
			calls++

			return nil
		},
	})
	assert.Equal(t, http.StatusOK, serve(later, freshPOST(t, body)))
	assert.Equal(t, 1, calls)
}
