package webhook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnparsedReason(t *testing.T) {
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
		item(`"amount":1.5`):                                   "data.statementItem.amount: expected an integer, got a number with a fraction or an exponent",
		item(`"amount":1e400`):                                 "data.statementItem.amount: expected an integer, got a number with a fraction or an exponent",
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
		`"comment":null,"Петро":1,"UA21":2,"list":[1,"a",{"k":false}],"type":"Inner"}},"extra":[]}`
	shape, isJSON, cut := eventShape([]byte(body), maxIssueURL)
	assert.True(t, isJSON)
	assert.False(t, cut)
	assert.Equal(t, `{"type":"StatementItem","data":{"account":string,"statementItem":{"id":string,"amount":number,`+
		`"hold":boolean,"comment":null,"?":number,"?":number,"list":[number,string,{"k":boolean}],"type":string}},"extra":[]}`,
		string(shape))

	for _, typ := range []string{`"UA213223130000026007233566001"`, `"Statement Item"`, `"Іван"`, `7`,
		`"` + strings.Repeat("A", 33) + `"`} {
		shape, _, _ := eventShape([]byte(`{"type":`+typ+`}`), maxIssueURL)
		assert.NotContains(t, string(shape), strings.Trim(typ, `"`))
	}

	shape, isJSON, _ = eventShape([]byte(`{"a":`), maxIssueURL)
	assert.False(t, isJSON)
	assert.Empty(t, shape)

	shape, _, cut = eventShape([]byte(`[`+strings.Repeat(`1,`, 1000)+`1]`), 100)
	assert.True(t, cut)
	assert.Len(t, shape, 100)
}

// leakMarkers are values a real event carries: an IBAN, a name in
// Cyrillic, an amount and a balance, a comment, a card mask. None is a
// word of Latin letters, which the report would keep as a key or type.
var leakMarkers = []string{
	"UA213223130000026007233566001",
	"Петренко Іван",
	"987654321",
	"4567890123",
	"leak-comment-7f3a",
	"537541******1234",
}

// leakyBodies puts the markers in every position: keys, values, nested
// objects, arrays, the type, and the values the decoder fails on (a
// number it quotes, a string epoch.Seconds' error would quote, a byte a
// syntax error would quote).
func leakyBodies() []string {
	iban, name, amount, balance, comment, card := leakMarkers[0], leakMarkers[1], leakMarkers[2],
		leakMarkers[3], leakMarkers[4], leakMarkers[5]
	return []string{
		// The amount is a fraction: the decoder's error quotes it.
		fmt.Sprintf(`{"type":"StatementItem","data":{"account":%q,"statementItem":{"id":%q,"amount":%s.5,"balance":%s,`+
			`"comment":%q,"counterIban":%q,"counterName":%q,%q:%q,"x":[%q,{%q:[%s,%s]}]}}}`,
			iban, card, amount, balance, comment, iban, name, comment, name, card, iban, amount, balance),
		// A number too large for int64: the decoder's error quotes it.
		fmt.Sprintf(`{"type":"StatementItem","data":{"account":%q,"statementItem":{"amount":%s%s%s,"counterName":%q}}}`,
			iban, amount, balance, amount, name),
		// time as a string: epoch.Seconds' error quotes the value.
		fmt.Sprintf(`{"type":"StatementItem","data":{"statementItem":{"time":"%s","comment":%q}}}`, balance, comment),
		// The type is a value too; data is broken.
		fmt.Sprintf(`{"type":%q,"data":{%q:%q,"account":[%q]}}`, iban, name, comment, card),
		// Keys only.
		fmt.Sprintf(`{%q:1,"data":{%q:{%q:true},"statementItem":{%q:2,"amount":"x"}}}`, iban, name, comment, card),
		// Not JSON: a syntax error quotes the byte it stopped at.
		fmt.Sprintf(`{"type":"StatementItem","data":{"account":%s}}`, comment),
		fmt.Sprintf(`%s %s`, name, iban),
		// Top level array.
		fmt.Sprintf(`[%q,%s,{%q:%q}]`, iban, amount, name, card),
	}
}

func assertNoMarker(t *testing.T, where, text string) {
	t.Helper()
	unescaped, err := url.QueryUnescape(text)
	if err != nil {
		unescaped = text
	}
	for _, m := range leakMarkers {
		assert.NotContains(t, text, m, where)
		assert.NotContains(t, unescaped, m, where)
		assert.NotContains(t, text, url.QueryEscape(m), where)
	}
	// Each digit run of an amount, even in part.
	for _, m := range []string{"98765", "45678", "7f3a"} {
		assert.NotContains(t, unescaped, m, where)
	}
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
		assertNoMarker(t, "OnError %+v", fmt.Sprintf("%+v %#v", err, err))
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
	assert.Equal(t, "Webhook event the SDK cannot read: "+u.Reason, q.Get("title"))
	assert.Equal(t, u.Report(), q.Get("body"))
	assert.Contains(t, u.Report(), "go-monobank-sdk/")
	assert.Contains(t, u.Report(), "go1.")
	assert.Contains(t, u.Report(), u.Reason)
	assert.Contains(t, u.Report(),
		`{"type":"StatementItem","data":{"account":string,"statementItem":{"id":string,"amount":string,"hold":boolean}}}`)
	assert.NotContains(t, u.Report(), "cut")

	assert.Equal(t, ErrUnparsed.Error()+": "+u.Reason+
		".\nPlease report it so we can fix it (nothing is sent automatically):\n"+u.IssueURL(), u.Message())
	assert.ErrorIs(t, u.err(), ErrUnparsed)

	// Not JSON: only the length.
	nj := newUnparsed([]byte("<html>Петренко</html>"))
	assert.Contains(t, nj.Report(), fmt.Sprintf("%d bytes", len(nj.Body)))
	assert.NotContains(t, nj.Report(), "```")

	// Built by hand, without Reason: worked out from Body.
	assert.Equal(t, u.Reason, Unparsed{Body: u.Body}.reason())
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
	report := parsed.Query().Get("body")
	assert.Equal(t, u.Report(), report)
	assert.Contains(t, report, "The shape is cut to fit the link.")
	assert.Contains(t, report, "...\n```")
}

func TestHandler_Unparsed(t *testing.T) {
	broken := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"tx","amount":"-100"}}}`

	t.Run("not JSON", func(t *testing.T) {
		var got *Unparsed
		h := newRelayHandler(t, Options{OnUnparsed: func(_ context.Context, u *Unparsed) error { got = u; return nil }})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, "{oops")))
		require.NotNil(t, got)
		assert.Equal(t, "{oops", string(got.Body))
		assert.Equal(t, "the body is not JSON", got.Reason)
	})

	t.Run("a field of another type", func(t *testing.T) {
		var got *Unparsed
		h := newRelayHandler(t, Options{
			OnUnparsed: func(_ context.Context, u *Unparsed) error { got = u; return nil },
			OnEvent:    func(context.Context, *Response) error { t.Error("OnEvent called"); return nil },
		})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, broken)))
		require.NotNil(t, got)
		assert.Equal(t, broken, string(got.Body))
		assert.Equal(t, "data.statementItem.amount: expected an integer, got a string", got.Reason)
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
			OnUnparsed:    func(context.Context, *Unparsed) error { t.Error("OnUnparsed called"); return nil },
			OnUnknownType: func(context.Context, []byte) { unknown++ },
		})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, `{"type":"NewKind","data":{"x":1}}`)))
		assert.Equal(t, 1, unknown)
	})

	// Accounts cannot be applied: the account of a body Parse refuses
	// cannot be read reliably, and dropping it would lose the event.
	t.Run("whatever the account", func(t *testing.T) {
		var calls int
		h := newRelayHandler(t, Options{
			Accounts:       []string{"mine"},
			OnOtherAccount: func(context.Context, *Response) { t.Error("OnOtherAccount called") },
			OnUnparsed:     func(context.Context, *Unparsed) error { calls++; return nil },
		})
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, broken)))
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, strings.Replace(broken, `"acc"`, `"mine"`, 1))))
		assert.Equal(t, 2, calls)
	})

	t.Run("too old", func(t *testing.T) {
		var log errLog
		h := newRelayHandler(t, Options{
			MaxEventAge: time.Hour,
			OnError:     log.add,
			OnUnparsed:  func(context.Context, *Unparsed) error { t.Error("OnUnparsed called"); return nil },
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

func (c *countingDeduper) Add(_ context.Context, k string) error { c.d.Add(k); return nil }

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
