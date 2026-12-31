package monobank_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// cutBody gives text and then breaks off.
type cutBody struct{ r io.Reader }

func (b cutBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err == io.EOF { //nolint:errorlint // as readers return it
		err = io.ErrUnexpectedEOF
	}

	return n, err
}

// notes are the ways in which the packages say that a write may have been done.
var notes = []string{
	"may have been", "the outcome is unknown: the bank answered 200", "do not repeat it", "may be cancelled",
	"the bank may have ", "an earlier attempt may have applied",
}

// lost is the status of a reply that does not come.
const lost = -1

// reply is one answer to a write: a status, 0 for the one the method expects,
// and a body, which breaks off if cut.
type reply struct {
	status int
	body   string
	cut    bool
}

// replies answers with each reply in turn and then with the last one again.
type replies struct {
	list []reply
	sent int
	// marked says that a request had what a call keeps for itself, which a
	// call that a hook makes with its context would share.
	marked bool
}

func (b *replies) Do(r *http.Request) (*http.Response, error) {
	a := b.list[min(b.sent, len(b.list)-1)]
	b.sent++
	b.marked = b.marked || errcode.IsMarked(r.Context())
	if a.status == lost {
		return nil, io.ErrUnexpectedEOF
	}
	body := io.Reader(strings.NewReader(a.body))
	if a.cut {
		body = cutBody{body}
	}

	return &http.Response{StatusCode: a.status, Header: http.Header{}, Request: r, Body: io.NopCloser(body)}, nil
}

func (b *replies) RoundTrip(r *http.Request) (*http.Response, error) { return b.Do(r) }

// writeCall is a method that changes something, with arguments it accepts.
type writeCall struct {
	call     func() error
	expected []int // the statuses of a success
	noData   bool  // it returns only an error
}

// writeCalls returns every method of the clients that sends a write, by the
// lists of TestEveryWriteIsSentOnceOrRepeatable. bank answers them.
func writeCalls(t *testing.T, bank *replies) map[string]writeCall {
	t.Helper()
	calls := clientCalls(t, bank, func(full string) bool {
		why := writesSentOnce[full] + writesRepeatable[full]

		return why != "" && !strings.Contains(why, "a read")
	})
	c, err := installment.New("store", "secret", installment.WithBaseURL("https://bank.example"),
		installment.WithHTTPClient(&http.Client{Transport: bank}))
	require.NoError(t, err)
	ctx, kopecks := t.Context(), installment.MoneyFromKopecks
	products := []installment.Product{{Name: "a", Count: 1, Sum: kopecks(100)}}
	cart := &installment.CreateQRCartRequest{
		QRID: "q", StoreOrderID: "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d", ResultCallback: "https://example.test/cb", Products: products,
	}
	order := &installment.CreateOrderRequest{
		StoreOrderID: "ORD-1", ClientPhone: "+380501234561", TotalSum: kopecks(250000), Products: products,
		Invoice:           installment.CreateOrderInvoice{Number: "INV-1", Date: "2026-05-13", Source: installment.SourceInternet},
		AvailablePrograms: []installment.Program{{AvailablePartsCount: []int{3}}},
	}
	for name, w := range map[string]writeCall{
		"CreateOrder":  {func() error { return fails(c.CreateOrder(ctx, order)) }, []int{201}, false},
		"ConfirmOrder": {func() error { return fails(c.ConfirmOrder(ctx, "o")) }, []int{200}, false},
		"RejectOrder":  {func() error { return fails(c.RejectOrder(ctx, "o")) }, []int{200}, false},
		"ReturnOrder": {func() error {
			return fails(c.ReturnOrder(ctx, &installment.ReturnRequest{OrderID: "o", StoreReturnID: "r", Sum: kopecks(100)}))
		}, []int{200}, false},
		"CreateQRCart":             {func() error { return c.CreateQRCart(ctx, cart) }, []int{201}, true},
		"CreateQRCartWithResponse": {func() error { return fails(c.CreateQRCartWithResponse(ctx, cart)) }, []int{201}, false},
		"CancelQRCart":             {func() error { return c.CancelQRCart(ctx, "q") }, []int{200}, true},
	} {
		_, ok := refusedBy(bank, w.call)
		require.True(t, ok, name)
		calls["installment."+name] = w
	}

	return calls
}

// refusedBy reports whether call sends a request, and the statuses it takes for
// a success.
func refusedBy(bank *replies, call func() error) (expected []int, ok bool) {
	bank.list, bank.sent = []reply{{status: http.StatusForbidden}}, 0
	var answer *monobank.APIError
	var own *installment.APIError
	err := call()
	if errors.As(err, &answer) {
		return answer.ExpectedStatusCodes, true
	}

	return nil, errors.As(err, &own)
}

// clientCalls returns the methods of the clients on the shared HTTP client that
// send a request and whose name pick takes. bank answers them.
func clientCalls(t *testing.T, bank *replies, pick func(full string) bool) map[string]writeCall {
	t.Helper()
	opts := []monobank.Option{monobank.WithHTTPDoer(bank), monobank.WithRetry(3, 1, 1)}
	calls, explicit := map[string]writeCall{}, explicitCalls(t)
	for name, c := range clients(t, "token", opts...) {
		if name == "openbanking" {
			c = openbanking.NewSandbox(opts...) // the only one that also sends RequestTestCertificate
		}
		v := reflect.ValueOf(c)
		for i := range v.NumMethod() {
			full := name + "." + v.Type().Method(i).Name
			if !pick(full) || v.Type().Method(i).Type.NumIn() < 2 || v.Type().Method(i).Type.In(1) != reflect.TypeFor[context.Context]() {
				continue
			}
			m := v.Method(i)
			w := writeCall{noData: m.Type().NumOut() == 1 && m.Type().Out(0).Kind() == reflect.Interface}
			tries := []func() error{}
			if f, ok := explicit[full]; ok {
				tries = append(tries, func() error { return f(t.Context(), c) })
			} else {
				for _, text := range texts {
					tries = append(tries, func() error { return lastError(t.Context(), m, text) })
				}
			}
			for _, call := range tries {
				if expected, ok := refusedBy(bank, call); ok {
					w.call, w.expected = call, expected

					break
				}
			}
			if assert.NotNil(t, w.call, "%s: no arguments it accepts", full) {
				calls[full] = w
			}
		}
	}

	return calls
}

// Every method that changes something says once that it may have been done
// unless the bank did it or refused it. The rules are those agreed in #587 and
// #633.
func TestEveryWrite_answers(t *testing.T) {
	if testing.Short() {
		t.Skip("compares a table, one call after another")
	}
	bank := &replies{}
	calls := writeCalls(t, bank)
	require.Greater(t, len(calls), 45)
	const noted, okOrNoted, ok = "noted", "nil or noted", "nil"
	for name, w := range calls {
		if name == "openbanking.RequestTestCertificate" {
			continue // creates nothing at the bank that a repeat could double
		}
		status := http.StatusOK
		if !slices.Contains(w.expected, http.StatusOK) {
			status = w.expected[0]
		}
		noContent, okForNoContent := noted, noted
		if slices.Contains(w.expected, http.StatusNoContent) || w.noData && status == http.StatusOK {
			noContent = ok
		}
		if status == http.StatusOK {
			okForNoContent = okOrNoted
		}
		broken := noted
		if status == http.StatusNoContent {
			broken = ok // it has no body
		}
		// Of a method that returns only an error (decision of 2026-12-31): a 200
		// is a success, unless a JSON object in it has an errCode.
		errCode, noErrCode, unusable := okOrNoted, okOrNoted, noted
		if w.noData {
			errCode, noErrCode, unusable = noted, ok, ok
			if status == http.StatusNoContent {
				errCode = ok
			}
		}
		empty := unusable
		if name == "acquiring.POSTransactionCancelWithResponse" {
			empty = ok // the spec gives its 200 no body
		}
		page := unusable
		pkg, _, _ := strings.Cut(name, ".")
		if pkg == "acquiring" || slices.Contains([]string{"business", "personal", "corporate"}, pkg) && status == http.StatusOK {
			page = noted // a page of a proxy proves nothing (decision of 2026-12-31 in #663, #664 and #666)
		}
		for kind, tc := range map[string]struct {
			list []reply
			want string
		}{
			"cut":              {[]reply{{0, `{"a":`, true}}, broken},
			"cut, nothing":     {[]reply{{0, "", true}}, broken},
			"empty object":     {[]reply{{0, `{}`, false}}, okOrNoted},
			"blank id":         {[]reply{{0, `{"id":" "}`, false}}, okOrNoted},
			"errCode":          {[]reply{{0, `{"errCode":"X","errText":"no"}`, false}}, errCode},
			"errCode, cut":     {[]reply{{0, `{"errCode":7}`, true}}, errCode},
			"errorCode":        {[]reply{{0, `{"errorCode":"X","id":"a"}`, false}}, errCode},
			"errorDescription": {[]reply{{0, `{"errorDescription":"no","id":"a"}`, false}}, errCode},
			"null errCode":     {[]reply{{0, `{"errCode":null}`, false}}, noErrCode},
			"blank errCode":    {[]reply{{0, `{"errCode":" "}`, false}}, noErrCode},
			"errCode in text":  {[]reply{{0, `"errCode"`, false}}, noErrCode},
			"errCode in list":  {[]reply{{0, `[{"errCode":"X"}]`, false}}, noErrCode},
			"empty":            {[]reply{{0, "", false}}, empty},
			"page":             {[]reply{{0, "<html>", false}}, page},
			"lost":             {[]reply{{lost, "", false}}, noted},
			"lost, then a 403": {[]reply{{lost, "", false}, {403, "", false}}, noted},
			"lost, then a 429": {[]reply{{lost, "", false}, {429, "", false}}, noted},
			"408":              {[]reply{{408, "", false}}, noted},
			"502":              {[]reply{{502, `{}`, false}}, noted},
			"503, cut":         {[]reply{{503, `{`, true}}, noted},
			"502, then a 403":  {[]reply{{502, "", false}, {403, "", false}}, noted},
			"502, then a 429":  {[]reply{{502, "", false}, {429, "", false}}, noted},
			"502, then lost":   {[]reply{{502, "", false}, {lost, "", false}}, noted},
			"429":              {[]reply{{429, `{}`, false}}, "refused"},
			"202":              {[]reply{{202, `{}`, false}}, noted},
			"202, cut":         {[]reply{{202, `{`, true}}, noted},
			"204":              {[]reply{{204, "", false}}, noContent},
			"200":              {[]reply{{200, "", false}}, okForNoContent},
			"502, then 202":    {[]reply{{502, "", false}, {202, "", false}}, noted},
			"refused":          {[]reply{{403, `{}`, false}}, "refused"},
			"429, then a 403":  {[]reply{{429, "", false}, {403, "", false}}, "refused"},
			"cut 403 to first": {[]reply{{403, `{`, true}}, "refused"},
		} {
			bank.sent, bank.list = 0, slices.Clone(tc.list)
			for i := range bank.list {
				if bank.list[i].status == 0 {
					bank.list[i].status = status
				}
			}
			err := w.call()
			said := 0
			if err != nil {
				for _, note := range notes {
					said += strings.Count(err.Error(), note)
				}
				assert.False(t, monobank.NotSent(err), "%s, %s", name, kind)
				assert.Equal(t, said > 0, monobank.MayHaveBeenDone(err), "%s, %s: %v", name, kind, err)
			}
			switch tc.want {
			case ok:
				assert.NoError(t, err, "%s, %s", name, kind)
			case "refused":
				require.Error(t, err, "%s, %s", name, kind)
				assert.Zero(t, said, "%s, %s: %v", name, kind, err)
			case noted:
				if assert.Error(t, err, "%s, %s", name, kind) {
					assert.Equal(t, 1, said, "%s, %s: %v", name, kind, err)
				}
			case okOrNoted:
				assert.True(t, err == nil || said == 1, "%s, %s: %v", name, kind, err)
			}
			if err != nil && tc.list[0].cut && tc.list[0].status == 0 && kind != "errCode, cut" {
				assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "%s, %s", name, kind)
			}
		}
	}
}

// A write whose JSON came whole before the break returns it.
func TestWrites_wholeJSONBeforeTheBreak(t *testing.T) {
	ctx := t.Context()
	for name, tc := range map[string]struct {
		status int
		body   string
		call   func(...monobank.Option) error
	}{
		"personal.CancelPayment": {200, `{"paymentId":"p","status":"canceled"}`, func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).CancelPayment(ctx, "p"))
		}},
		"personal.CreatePayment": {200, `{"paymentId":"p"}`, func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).CreatePayment(ctx, personal.PaymentCreateRequest{
				ExternalID: "order", Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: "0500000000"},
				Amount: money.New(15000, currency.UAH), Purpose: "purpose", CallbackURL: "https://example.test/callback",
			}))
		}},
		"corporate.Auth": {200, `{"tokenRequestId":"r","acceptUrl":"https://a.example"}`, func(o ...monobank.Option) error {
			c, err := corporate.New(publicMaker{}, o...)
			require.NoError(t, err)

			return fails(c.AuthWithOptions(ctx, "", corporate.AuthOptions{}))
		}},
		"business.SendPayslipsToMobile": {200, `{"result":{"status":"ok","employeesSent":1}}`, func(o ...monobank.Option) error {
			return fails(business.New("tok", o...).SendPayslipsToMobile(ctx, "2026-01"))
		}},
	} {
		doer := monobank.WithHTTPDoer(doFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Header: http.Header{}, Request: r, Body: io.NopCloser(cutBody{strings.NewReader(tc.body)})}, nil
		}))
		assert.NoError(t, tc.call(doer), name)
	}
}
