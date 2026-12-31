package webhook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// reporting is a handler whose key is that of otherPrivKey.
func reporting(t *testing.T, change func(*Options)) http.Handler {
	t.Helper()
	opts := Options{
		Keys: &fakeKeyProvider{key: &bank.ServerKey{ID: "1", PubKey: &otherPrivKey().PublicKey}},
		OnEvent: func(_ context.Context, e *Response) error {
			e.Type = "changed by the application"

			return nil
		},
		OnUnparsed: func(_ context.Context, u *Unparsed) error { clear(u.Body); return nil },
	}
	if change != nil {
		change(&opts)
	}
	h, err := NewHandler(context.Background(), opts)
	require.NoError(t, err)

	return h
}

const (
	brokenPayment = `{"paymentId":"SECRET","status":"done","amount":"SECRET","ccy":980,"purpose":"SECRET"}`
	newState      = `{"paymentId":"SECRET","status":"newState","amount":4200,"ccy":980}`
	brokenAmount  = `{"type":"StatementItem","data":{"account":"SECRET","statementItem":{"id":"SECRET","time":1789043696,"amount":"SECRET"}}}`
	noID          = `{"type":"StatementItem","data":{"account":"SECRET","statementItem":{"time":1789043696,"amount":1}}}`
	newType       = `{"type":"NewKind","data":["SECRET"]}`
)

func TestHandler_Undocumented(t *testing.T) {
	signed := func(body string) *http.Request { return signedPOST(body, signWith(t, otherPrivKey(), body), "1") }
	forgeries := map[string]func(string) *http.Request{
		"missing": func(body string) *http.Request {
			r := signed(body)
			r.Header.Del("X-Sign")

			return r
		},
		"not a signature": func(body string) *http.Request { return signedPOST(body, "%%%", "1") },
		"of another body": func(body string) *http.Request { return signedPOST(body, signWith(t, otherPrivKey(), body+" "), "1") },
		"foreign":         func(body string) *http.Request { return signedPOST(body, signWith(t, strangerKey(), body), "1") },
		"foreign key id":  func(body string) *http.Request { return signedPOST(body, signWith(t, strangerKey(), body), "2") },
	}
	const at = "webhook:statement "
	event := func(top, item string) string { // an old one is ignored
		return fmt.Sprintf(`{%s"type":"StatementItem","data":{"account":"SECRET","statementItem":{%s"id":"SECRET","time":%d,"amount":1,"currencyCode":980}}}`,
			top, item, time.Now().Unix())
	}
	deliveries := map[string]undoctest.Delivery{
		"broken field": undoctest.Signed(brokenAmount, 200, at+`unparsed "data.statementItem.amount" answered-200-to-OnUnparsed 200`),
		"new type":     undoctest.Signed(newType, 200, at+`unknown-value "type" answered-200-to-OnUnknownType 200`),
		"new fields": undoctest.Signed(event(`"SECRET":1,`, `"SECRET":{"id":1},`), 200,
			at+`new-field "?" decoded-as-unknown 200`, at+`new-field "data.statementItem.?" decoded-as-unknown 200`),
		"known": undoctest.Signed(event("", ""), 200),
		// These go where they went, and are no behaviour a report describes.
		"no id":   undoctest.Signed(noID, 200),
		"no type": undoctest.Signed(`{}`, 200),
		"empty":   undoctest.Signed(`{"type":""}`, 200),
		// Two keys that encoding/json takes for one: a repeat is no such
		// behaviour, and data may have any shape in a type that is not known.
		"type twice":        undoctest.Signed(`{"type":"NewKind","Type":"StatementItem","data":["SECRET"]}`, 200),
		"type twice, known": undoctest.Signed(`{"type":"StatementItem","Type":"SECRET","data":{}}`, 200),
		// A field of another type is told all the same.
		"repeat beside a broken field": undoctest.Signed(`{"type":"StatementItem","data":{"account":7,"x":1,"x":2}}`, 200,
			at+`unparsed "data.account" answered-200-to-OnUnparsed 200`),
		"type null": undoctest.Signed(`{"type":null}`, 200),
	}
	undoctest.Receiver(t, func() http.Handler { return reporting(t, nil) }, signed, deliveries, forgeries)

	failing := errors.New("x")
	onPayment := func(o *Options) {
		o.OnPayment = func(_ context.Context, p *personal.PaymentStatus) error { p.Status = "changed"; return nil }
	}
	for name, tt := range map[string]struct {
		change func(*Options)
		body   string
		status int
		want   []string
	}{
		"without OnUnparsed": {func(o *Options) { o.OnUnparsed = nil }, brokenAmount, 200, []string{at + `unparsed "data.statementItem.amount" answered-200-to-OnUnparsed 200`}},
		"OnUnparsed fails":   {func(o *Options) { o.OnUnparsed = func(context.Context, *Unparsed) error { return failing } }, brokenAmount, 500, []string{at + `unparsed "data.statementItem.amount" answered-500 500`}},
		"OnUnknownEvent":     {func(o *Options) { o.OnUnknownEvent = func(context.Context, []byte) error { return nil } }, newType, 200, []string{at + `unknown-value "type" answered-200-to-OnUnknownType 200`}},
		"it fails":           {func(o *Options) { o.OnUnknownEvent = func(context.Context, []byte) error { return failing } }, newType, 500, nil},
		"other account":      {func(o *Options) { o.Accounts = []string{"mine"} }, brokenAmount, 200, nil},
		"too old":            {func(o *Options) { o.MaxEventAge = time.Second }, brokenAmount, 200, nil},
		"payment":            {onPayment, brokenPayment, 200, []string{at + `unparsed "amount" answered-200-to-OnUnparsed 200`}},
		"payment's state":    {onPayment, newState, 200, []string{at + `unknown-value "status" decoded-as-unknown 200`}},
		"payment's new field": {
			onPayment, `{"paymentId":"SECRET","status":"success","amount":4200,"ccy":980,"receiver":{"SECRET":"SECRET"}}`, 200,
			[]string{at + `new-field "receiver.?" decoded-as-unknown 200`},
		},
		"payment, no id":  {onPayment, `{"paymentId":"","status":"newState","amount":4200,"ccy":980}`, 200, nil},
		"nobody takes it": {nil, newState, 200, nil},
	} {
		status, reports := undoctest.Serve(t, reporting(t, tt.change), signed(tt.body))
		assert.Equal(t, tt.status, status, name)
		var got []string
		for _, r := range reports {
			got = append(got, undoctest.Brief(r))
		}
		assert.Equal(t, tt.want, got, name)
	}
}

type wrappedKeys struct{ *bank.Client }

func TestHandler_ReportsVia(t *testing.T) {
	custom := bank.New(monobank.WithHTTPClient(&http.Client{}))
	moved := bank.New(monobank.WithBaseURL("https://example.com"))
	own := bank.New()
	for name, tt := range map[string]struct {
		keys KeyProvider
		want undoc.Via
	}{
		"own client":  {own, undoc.Via{KeysFromBank: true}},
		"HTTP client": {custom, undoc.Via{Options: undoc.OptHTTPClient, KeysFromBank: true}},
		"base URL":    {moved, undoc.Via{Options: undoc.OptBaseURL, KeysFromBank: true}},
		"wrapped":     {wrappedKeys{own}, undoc.Via{}},
		"application": {&fakeKeyProvider{}, undoc.Via{}},
	} {
		h := &Handler{opts: Options{Keys: tt.keys}}
		d := h.delivered(httptest.NewRequest(http.MethodPost, "/", http.NoBody), nil)
		assert.Equal(t, tt.want, d.Via, name)
	}
}

func TestModels_Described(t *testing.T) {
	assert.Empty(t, models().Undescribed(reflect.TypeFor[Response](), reflect.TypeFor[personal.PaymentStatus]()))
}

// Once detection has stopped nothing is worked out for it.
func TestHandler_StoppedDetection(t *testing.T) {
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
	undoc.Configure(&undoc.Settings{Logger: slog.New(slog.DiscardHandler)})
	h := &Handler{opts: Options{Keys: bank.New()}}
	r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	assert.NotZero(t, h.delivered(r, []byte(newType)).Where)
	undoc.Guard(nil, func() { panic("x") })
	assert.Zero(t, h.delivered(r, []byte(newType)))
	assert.Empty(t, typeOf([]byte(newType)))
}
