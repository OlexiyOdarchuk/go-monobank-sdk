package webhook

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// received collects what a handler gives to the caller's functions.
type received struct {
	mu       sync.Mutex
	events   []*Response
	unparsed []*Unparsed
	unknown  []string
	payments []*personal.PaymentStatus
	errs     []error
	// fail is returned by the functions that can return an error.
	fail error
}

func (g *received) note(f func()) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()

	return g.fail
}

func (g *received) onUnparsed(_ context.Context, u *Unparsed) error {
	return g.note(func() { g.unparsed = append(g.unparsed, u) })
}

func (g *received) onUnknown(_ context.Context, raw []byte) error {
	return g.note(func() { g.unknown = append(g.unknown, string(raw)) })
}

func (g *received) onUnknownType(ctx context.Context, raw []byte) { _ = g.onUnknown(ctx, raw) }

func (g *received) onPayment(_ context.Context, p *personal.PaymentStatus) error {
	return g.note(func() { g.payments = append(g.payments, p) })
}

// calls is how many times any function but OnError ran.
func (g *received) calls() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	return len(g.events) + len(g.unparsed) + len(g.unknown) + len(g.payments)
}

// sendHTTP posts body to a server on a real connection.
func sendHTTP(t *testing.T, url, body, sign, keyID string) int {
	t.Helper()
	r, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	require.NoError(t, err)
	if sign != "" {
		r.Header.Set("X-Sign", sign)
	}
	r.Header.Set("X-Key-Id", keyID)
	res, err := http.DefaultClient.Do(r)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())

	return res.StatusCode
}

// overHTTP serves a handler with opts on a real connection. OnEvent and
// OnError record into g; post sends a signed body.
func (g *received) overHTTP(t *testing.T, opts Options) (post func(body string) int) {
	t.Helper()
	opts.OnEvent = func(_ context.Context, e *Response) error {
		return g.note(func() { g.events = append(g.events, e) })
	}
	opts.OnError = func(err error) { _ = g.note(func() { g.errs = append(g.errs, err) }) }
	srv := httptest.NewServer(newRelayHandler(t, opts))
	t.Cleanup(srv.Close)

	return func(body string) int {
		t.Helper()

		return sendHTTP(t, srv.URL, body, signWith(t, otherPrivKey(), body), "k1")
	}
}

func statementBody(account, item string) string {
	return `{"type":"StatementItem","data":{` + account + `"statementItem":{` + item + `}}}`
}

const currencyRange = "data.statementItem.currencyCode: expected an integer, got an integer out of range"

const wholeItem = `"id":"tx","time":1554466347,"amount":-95000,"currencyCode":980`

// The spec shows account, id, time, amount and currencyCode in every event.
// One without them must not reach OnEvent with zero values.
func TestHandler_incompleteEventsGoToOnUnparsed(t *testing.T) {
	const acc = `"account":"acc",`
	for name, tc := range map[string]struct{ body, reason string }{
		"no id":             {statementBody(acc, `"time":1,"amount":1,"currencyCode":980`), "data.statementItem.id: missing"},
		"empty id":          {statementBody(acc, `"id":"","time":1,"amount":1,"currencyCode":980`), "data.statementItem.id: missing"},
		"null id":           {statementBody(acc, `"id":null,"time":1,"amount":1,"currencyCode":980`), "data.statementItem.id: missing"},
		"no time":           {statementBody(acc, `"id":"tx","amount":1,"currencyCode":980`), "data.statementItem.time: missing"},
		"null time":         {statementBody(acc, `"id":"tx","time":null,"amount":1,"currencyCode":980`), "data.statementItem.time: missing"},
		"no amount":         {statementBody(acc, `"id":"tx","time":1,"currencyCode":980`), "data.statementItem.amount: missing"},
		"null amount":       {statementBody(acc, `"id":"tx","time":1,"amount":null,"currencyCode":980`), "data.statementItem.amount: missing"},
		"no currency":       {statementBody(acc, `"id":"tx","time":1,"amount":1`), "data.statementItem.currencyCode: missing"},
		"currency 0":        {statementBody(acc, `"id":"tx","time":1,"amount":1,"currencyCode":0`), "data.statementItem.currencyCode: missing"},
		"currency 1000":     {statementBody(acc, `"id":"tx","time":1,"amount":1,"currencyCode":1000`), currencyRange},
		"currency below 0":  {statementBody(acc, `"id":"tx","time":1,"amount":1,"currencyCode":-980`), currencyRange},
		"currency \"000\"":  {statementBody(acc, `"id":"tx","time":1,"amount":1,"currencyCode":"000"`), "data.statementItem.currencyCode: expected an integer, got a string"},
		"currency letters":  {statementBody(acc, `"id":"tx","time":1,"amount":1,"currencyCode":"UAH"`), "data.statementItem.currencyCode: expected an integer, got a string"},
		"null currency":     {statementBody(acc, `"id":"tx","time":1,"amount":1,"currencyCode":null`), "data.statementItem.currencyCode: missing"},
		"no statement item": {`{"type":"StatementItem","data":{"account":"acc"}}`, "data.statementItem: missing"},
		"only a type":       {`{"type":"StatementItem"}`, "data.statementItem: missing"},
	} {
		t.Run(name, func(t *testing.T) {
			g := &received{}
			assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{})(tc.body))
			assert.Zero(t, g.calls())
			require.Len(t, g.errs, 1, "without OnUnparsed the event is reported")
			require.ErrorIs(t, g.errs[0], ErrUnparsed)
			assert.Contains(t, g.errs[0].Error(), tc.reason)

			g = &received{}
			assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{OnUnparsed: g.onUnparsed})(tc.body))
			assert.Empty(t, g.events)
			assert.Empty(t, g.errs)
			require.Len(t, g.unparsed, 1)
			assert.Equal(t, tc.body, string(g.unparsed[0].Body))
			assert.Equal(t, tc.reason, g.unparsed[0].Reason)
			assert.Equal(t, tc.reason, Unparsed{Body: []byte(tc.body)}.reason(), "worked out from the body alone")
		})
	}
}

// Zero is a value: only an absent one makes an event incomplete.
func TestHandler_zeroAmountAndTimeAreValues(t *testing.T) {
	g := &received{}
	assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{})(
		statementBody(`"account":"acc",`, `"id":"tx","time":0,"amount":0,"currencyCode":980`)))
	assert.Len(t, g.events, 1)
	assert.Empty(t, g.errs)
}

// An event without an account cannot be matched against Accounts, so it is
// not taken for another account's.
func TestHandler_eventWithoutAccountIsNotLost(t *testing.T) {
	for name, account := range map[string]string{
		"missing": ``, "null": `"account":null,`, "empty": `"account":"",`,
	} {
		t.Run(name, func(t *testing.T) {
			body := statementBody(account, wholeItem)
			g := &received{}
			assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{Accounts: []string{"mine"}, OnUnparsed: g.onUnparsed})(body))
			require.Len(t, g.unparsed, 1)
			assert.Equal(t, "data.account: missing", g.unparsed[0].Reason)
			assert.Empty(t, g.events)

			g = &received{}
			assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{Accounts: []string{"mine"}})(body))
			require.Len(t, g.errs, 1)
			require.ErrorIs(t, g.errs[0], ErrUnparsed)

			// Without Accounts nothing depends on the account.
			g = &received{}
			assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{})(body))
			assert.Len(t, g.events, 1)
		})
	}

	t.Run("incomplete event of another account", func(t *testing.T) {
		g := &received{}
		assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{
			Accounts:       []string{"mine"},
			OnOtherAccount: func(context.Context, *Response) { t.Error("OnOtherAccount got an event with empty fields") },
		})(statementBody(`"account":"theirs",`, `"id":"tx"`)))
		require.Len(t, g.errs, 1)
		require.ErrorIs(t, g.errs[0], ErrUnparsedOtherAccount)
		assert.NotContains(t, g.errs[0].Error(), "theirs")
	})
}

const futureEvent = `{"type":"Future","data":{"x":1}}`

func TestHandler_OnUnknownTypeIsDeduplicated(t *testing.T) {
	g := &received{}
	post := g.overHTTP(t, Options{OnUnknownType: g.onUnknownType})
	assert.Equal(t, http.StatusOK, post(futureEvent))
	assert.Equal(t, http.StatusOK, post(futureEvent))
	assert.Len(t, g.unknown, 1)
	assert.Empty(t, g.errs)

	assert.Equal(t, http.StatusOK, post(`{"type":"Future","data":{"x":2}}`), "another body is another event")
	assert.Len(t, g.unknown, 2)

	// Nothing in such a body tells one event from the next.
	assert.Equal(t, http.StatusOK, post(`{"type":"Ping"}`))
	assert.Equal(t, http.StatusOK, post(`{"type":"Ping"}`))
	assert.Len(t, g.unknown, 4)
}

func TestHandler_unknownTypeWithoutAFunctionIsReported(t *testing.T) {
	g := &received{}
	assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{})(futureEvent))
	require.Len(t, g.errs, 1)
	require.ErrorIs(t, g.errs[0], ErrUnknownType)
	assert.NotContains(t, g.errs[0].Error(), "Future", "no value from the body")
}

// The bank hanging up does not cancel these functions, EventTimeout does.
func TestHandler_unknownAndPaymentRunOnTheEventContext(t *testing.T) {
	check := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("cancelled with the request: %w", err)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > time.Minute {
			return errors.New("EventTimeout does not bound it")
		}

		return nil
	}
	h := newRelayHandler(t, Options{
		EventTimeout: time.Minute,
		OnUnknownType: func(ctx context.Context, _ []byte) {
			if err := check(ctx); err != nil {
				t.Error(err)
			}
		},
		OnPayment: func(ctx context.Context, _ *personal.PaymentStatus) error { return check(ctx) },
	})
	require.NoError(t, h.Warm(context.Background()))
	for _, body := range []string{`{"type":"Ping"}`, futureEvent, paymentBody} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, freshPOST(t, body).WithContext(ctx))
		assert.Equal(t, http.StatusOK, w.Code, body)
	}
}

// The example of ClientPaymentStatus in the personal spec (v261218).
const paymentBody = `{"paymentId":"2026121500012345","externalId":"order-2026-000123","status":"success",` +
	`"amount":15000,"ccy":980,"purpose":"Оплата за послуги","receiver":{"type":"card","masked":"444403******1902"},` +
	`"legs":[],"expiresAt":"2026-12-15T10:03:00Z","modified":"2026-12-15T10:00:21.123456Z"}`

func TestHandler_OnPayment(t *testing.T) {
	g := &received{fail: errors.New("store down")}
	post := g.overHTTP(t, Options{
		Accounts:   []string{"mine"},
		OnUnparsed: g.onUnparsed, OnUnknownType: g.onUnknownType, OnPayment: g.onPayment,
	})
	assert.Equal(t, http.StatusInternalServerError, post(paymentBody))
	g.fail = nil
	assert.Equal(t, http.StatusOK, post(paymentBody))
	assert.Equal(t, http.StatusOK, post(paymentBody))
	require.Len(t, g.payments, 2, "the failed delivery and the one after it")
	p := g.payments[1]
	assert.Equal(t, "2026121500012345", p.PaymentID)
	assert.Equal(t, "order-2026-000123", p.ExternalID)
	assert.Equal(t, personal.PaymentState("success"), p.Status)
	assert.Equal(t, int64(15000), p.Amount.Minor)
	assert.Empty(t, g.unknown)
	assert.Empty(t, g.unparsed)

	for body, reason := range map[string]string{
		`{"paymentId":"","status":"success","amount":1,"ccy":980}`:    "paymentId: missing",
		`{"paymentId":null,"status":"failed","amount":1,"ccy":980}`:   "paymentId: missing",
		`{"paymentId":7,"status":"success","amount":1,"ccy":980}`:     "paymentId: expected a string, got a number",
		`{"paymentId":"p","amount":1,"ccy":980}`:                      "status: missing",
		`{"paymentId":"p","status":[],"amount":1,"ccy":980}`:          "status: expected a string, got an array",
		`{"paymentId":"p","status":"success","ccy":980}`:              "amount: missing",
		`{"paymentId":"p","status":"success","amount":"1","ccy":980}`: "amount: expected an integer, got a string",
		`{"paymentId":"p","status":"success","amount":1}`:             "ccy: missing",
		`{"paymentId":"p","status":"success","amount":1,"ccy":"UAH"}`: "ccy: expected an integer, got a string",
		`{"paymentId":"p","status":"success","amount":1,"ccy":0}`:     "ccy: missing",
		`{"paymentId":"p","status":"success","amount":1,"ccy":1000}`:  "ccy: expected an integer, got an integer out of range",
		`{"paymentId":"p","status":"success","amount":1,"ccy":-980}`:  "ccy: expected an integer, got an integer out of range",
	} {
		g.unparsed = nil
		assert.Equal(t, http.StatusOK, post(body), body)
		require.Len(t, g.unparsed, 1, body)
		assert.Equal(t, reason, g.unparsed[0].Reason, body)
		assert.Equal(t, reason, Unparsed{Body: []byte(body)}.reason(), body)
		assert.Contains(t, g.unparsed[0].Report(), `"paymentId"`, "the report keeps the name of the field")
	}
	assert.Len(t, g.payments, 2)

	// With a type it is an event, whatever else it carries.
	assert.Equal(t, http.StatusOK, post(`{"type":"Payment","paymentId":"p","status":"success","amount":1,"ccy":980,"data":{}}`))
	assert.Len(t, g.unknown, 1)
	assert.Len(t, g.payments, 2)
}

// Without OnPayment the body goes where unknown types go, as before.
func TestHandler_paymentWithoutOnPayment(t *testing.T) {
	g := &received{}
	post := g.overHTTP(t, Options{OnUnknownType: g.onUnknownType})
	assert.Equal(t, http.StatusOK, post(paymentBody))
	assert.Equal(t, http.StatusOK, post(paymentBody))
	assert.Equal(t, []string{paymentBody}, g.unknown)

	g = &received{}
	assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{})(paymentBody))
	require.Len(t, g.errs, 1)
	require.ErrorIs(t, g.errs[0], ErrUnknownType)
	assert.Contains(t, g.errs[0].Error(), "OnPayment")
	assert.NotContains(t, g.errs[0].Error(), "2026121500012345")
}

// The relay gets such a body once: a repeat stops at the deduper.
func TestHandler_unknownTypeIsRelayedOnce(t *testing.T) {
	rl := &fakeRelay{}
	h := newRelayHandler(t, Options{Relay: rl, OnUnknownType: func(context.Context, []byte) {}})
	for range 2 {
		assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, futureEvent)))
	}
	assert.Len(t, rl.forwarded(), 1)
}

// Every path starts after the signature: a delivery that does not verify is
// refused whatever its body, and nothing but OnError hears of it.
func TestHandler_nothingBeforeTheSignature(t *testing.T) {
	for name, body := range map[string]string{
		"event":              statementBody(`"account":"mine",`, wholeItem),
		"another account":    statementBody(`"account":"theirs",`, wholeItem),
		"without an id":      statementBody(`"account":"mine",`, `"time":1,"amount":1,"currencyCode":980`),
		"without account":    statementBody(``, wholeItem),
		"old":                statementBody(`"account":"mine",`, `"id":"tx","time":1,"amount":1,"currencyCode":980`),
		"not JSON":           `{oops`,
		"unknown type":       futureEvent,
		"payment":            paymentBody,
		"incomplete payment": `{"paymentId":"p"}`,
	} {
		for forgery, sign := range map[string]string{
			"missing":                 "",
			"not base64":              "%%%",
			"wrong":                   signWith(t, otherPrivKey(), body)[:44] + signWith(t, otherPrivKey(), body+"x")[44:],
			"of another key":          signWith(t, strangerKey(), body),
			"valid over another body": signWith(t, otherPrivKey(), body+" "),
		} {
			t.Run(name+"/"+forgery, func(t *testing.T) {
				g, spy, rl := &received{}, &spyClaims{}, &fakeRelay{}
				h := newRelayHandler(t, Options{
					Relay: rl, DedupClaim: spy, Accounts: []string{"mine"},
					OnEvent:        func(context.Context, *Response) error { t.Error("OnEvent called"); return nil },
					OnOtherAccount: func(context.Context, *Response) { t.Error("OnOtherAccount called") },
					OnUnparsed:     g.onUnparsed, OnUnknownType: g.onUnknownType, OnPayment: g.onPayment,
					OnError: func(err error) { _ = g.note(func() { g.errs = append(g.errs, err) }) },
				})
				locked := 0
				h.inflight.OnLock = func(string) { locked++ }
				srv := httptest.NewServer(h)
				defer srv.Close()
				assert.Equal(t, http.StatusUnauthorized, sendHTTP(t, srv.URL, body, sign, "k1"))
				assert.Zero(t, g.calls())
				assert.Zero(t, spy.calls.Load(), "the deduper was asked")
				assert.Zero(t, locked, "the delivery took a place in the queue")
				assert.Empty(t, rl.forwarded())
				require.Len(t, g.errs, 1)
				for _, not := range []error{ErrUnparsed, ErrUnparsedOtherAccount, ErrUnknownType, ErrEventTooOld} {
					assert.NotErrorIs(t, g.errs[0], not)
				}
			})
		}
	}
}

// strangerKey is a valid key that is not the bank's.
func strangerKey() *ecdsa.PrivateKey {
	return secp256k1.PrivKeyFromBytes([]byte("a key of somebody else, 32 bytes")).ToECDSA()
}
