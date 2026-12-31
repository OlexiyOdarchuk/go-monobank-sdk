package webhook

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const repeatPayment = `{"paymentId":"p-1","status":"success","amount":15000,"ccy":980}`

// repeatedKeys are bodies that have a key twice, with the reason. Those of
// monobank-rs (a_key_that_came_twice_is_no_event_however_deep and the
// repeats of a payment) are marked.
var repeatedKeys = map[string]struct{ body, reason string }{
	"top": {strings.Replace(statementBody(`"account":"mine",`, wholeItem), `{`, `{"type":"StatementItem",`, 1), "type: repeated"},
	// monobank-rs
	"amount": {statementBody(`"account":"mine",`, wholeItem+`,"amount":95000`), "data.statementItem.amount: repeated"},
	"data":   {strings.Replace(statementBody(`"account":"mine",`, wholeItem), `"data":`, `"data":null,"data":`, 1), "data: repeated"},
	// An event of a type the SDK does not know, from monobank-rs.
	"unknown type":            {`{"type":"Other","data":{"PRIVATE":1,"PRIVATE":2}}`, "the body has a key twice"},
	"unknown type, in a list": {`{"type":"Other","data":[{"name":{"id":1,"id":2}}]}`, "the body has a key twice"},
	"unknown type, data":      {`{"type":"Other","data":1,"data":2}`, "data: repeated"},
	// Payments, from monobank-rs.
	"payment amount": {strings.Replace(repeatPayment, `"amount":15000`, `"amount":15000,"amount":1`, 1), "amount: repeated"},
	"payment id":     {strings.Replace(repeatPayment, `"paymentId":"p-1"`, `"paymentId":"p-1","paymentId":"p-2"`, 1), "paymentId: repeated"},

	"payment status, other case": {strings.Replace(repeatPayment, `{`, `{"STATUS":"failed",`, 1), "status: repeated"},
	"other case":                 {statementBody(`"account":"mine",`, wholeItem+`,"Amount":95000`), "data.statementItem.amount: repeated"},
	"the same value":             {statementBody(`"account":"mine",`, wholeItem+`,"id":"tx"`), "data.statementItem.id: repeated"},
	"by an escape":               {statementBody(`"account":"mine",`, wholeItem+`,"\u0069d":"tx"`), "data.statementItem.id: repeated"},
	"new key":                    {statementBody(`"account":"mine",`, wholeItem+`,"PRIVATE":1,"PRIVATE":2`), "the body has a key twice"},
	"new object in a list":       {statementBody(`"account":"mine",`, wholeItem+`,"new":[{"PRIVATE":1,"PRIVATE":2}]`), "the body has a key twice"},
}

func TestParse_repeatedKey(t *testing.T) {
	for name, tc := range repeatedKeys {
		t.Run(name, func(t *testing.T) {
			got, err := Parse([]byte(tc.body))
			require.Error(t, err)
			if json.Unmarshal([]byte(tc.body), new(Response)) == nil { // else data has another shape
				require.EqualError(t, err, "decode webhook: "+tc.reason)
			}
			assert.Nil(t, got)
			require.NotErrorIs(t, err, ErrUnknownType)
			assert.Equal(t, tc.reason, Unparsed{Body: []byte(tc.body)}.reason())
		})
	}
	// One name in two objects, or in another case when the SDK does not know
	// it, is no repeat.
	for _, body := range []string{
		statementBody(`"account":"mine",`, wholeItem+`,"new":{"id":"tx","in":[{"id":1},{"id":1}]},"New":1`),
		statementBody(`"account":"mine","id":1,`, wholeItem),
	} {
		_, err := Parse([]byte(body))
		require.NoError(t, err, body)
	}
	_, err := Parse([]byte(`{"type":"Other","data":{"n":[{"id":1},{"id":1,"in":{"id":1}}]}}`))
	require.ErrorIs(t, err, ErrUnknownType)
}

func TestHandler_repeatedKeyIsUnparsed(t *testing.T) {
	for name, tc := range repeatedKeys {
		t.Run(name, func(t *testing.T) {
			g, dedup := &received{}, NewMemoryDeduper(8)
			post := g.overHTTP(t, Options{
				Dedup: dedup, OnUnparsed: g.onUnparsed, OnPayment: g.onPayment, OnUnknownEvent: g.onUnknown,
			})
			assert.Equal(t, http.StatusOK, post(tc.body))
			require.Len(t, g.unparsed, 1)
			assert.Equal(t, 1, g.calls())
			assert.Equal(t, tc.reason, g.unparsed[0].Reason)
			assert.Equal(t, tc.body, string(g.unparsed[0].Body))
			assert.NotContains(t, g.unparsed[0].Message(), "PRIVATE")
			assert.True(t, dedup.Has(unparsedKey([]byte(tc.body))))
			assert.Equal(t, 1, dedup.Len())
			assert.Equal(t, http.StatusOK, post(tc.body))
			assert.Equal(t, 1, g.calls(), "a redelivery")

			// Without the functions OnError hears of it, and of no payment.
			g = &received{}
			assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{})(tc.body))
			assert.Zero(t, g.calls())
			require.Len(t, g.errs, 1)
			require.ErrorIs(t, g.errs[0], ErrUnparsed)
			assert.NotContains(t, g.errs[0].Error(), "PRIVATE")
		})
	}
}

// Without the bank's signature a repeated key changes nothing.
func TestHandler_repeatedKeyWithoutASignature(t *testing.T) {
	for name, tc := range repeatedKeys {
		g, dedup := &received{}, NewMemoryDeduper(8)
		h := newRelayHandler(t, Options{Dedup: dedup, OnUnparsed: g.onUnparsed})
		r := freshPOST(t, tc.body)
		r.Header.Set("X-Sign", signWith(t, otherPrivKey(), tc.body+" "))
		assert.Equal(t, http.StatusUnauthorized, serve(h, r), name)
		assert.Zero(t, g.calls(), name)
		assert.Zero(t, dedup.Len(), name)
	}
}

// The relay selects by the body and gets it, and the event as it is read
// without the rule, so its filters, Match and record key stay as they were.
func TestHandler_repeatedKeyIsRelayedAsBefore(t *testing.T) {
	g, rl := &received{}, &fakeRelay{}
	post := g.overHTTP(t, Options{Relay: rl, NoDedup: true, OnUnparsed: g.onUnparsed})
	body := strings.Replace(freshBody("mine", "tx", time.Now()), `"amount":-100`, `"amount":-100 , "amount" : 95000`, 1)
	assert.Equal(t, http.StatusOK, post(body))
	require.Len(t, rl.forwarded(), 1)
	d := rl.forwarded()[0]
	assert.Equal(t, body, string(d.Body))
	require.NotNil(t, d.Event)
	assert.Equal(t, "tx", d.Event.Data.Transaction.ID)
	assert.Equal(t, int64(95000), d.Event.Data.Transaction.Amount.Minor)
	assert.Len(t, g.unparsed, 1)
}

// Of two times neither is the event's, so the age is not checked and the
// event is not dropped; one time is checked as always.
func TestHandler_repeatedKeyAndTheAge(t *testing.T) {
	for item, want := range map[string]int{
		wholeItem + `,"time":1554466347`: 1,
		wholeItem + `,"amount":1`:        0,
	} {
		g := &received{}
		post := g.overHTTP(t, Options{MaxEventAge: time.Hour, OnUnparsed: g.onUnparsed})
		assert.Equal(t, http.StatusOK, post(statementBody(`"account":"mine",`, item)))
		assert.Len(t, g.unparsed, want, item)
		assert.Empty(t, g.events)
	}
}

func TestHandler_repeatedKeyAndAccounts(t *testing.T) {
	for account, want := range map[string]int{
		`"account":"mine",`:                   1,
		`"account":"other",`:                  0,
		`"account":"other","account":"mine",`: 1,
		`"account":"mine","account":"other",`: 1,
	} {
		g := &received{}
		post := g.overHTTP(t, Options{Accounts: []string{"mine"}, OnUnparsed: g.onUnparsed})
		assert.Equal(t, http.StatusOK, post(statementBody(account, wholeItem+`,"amount":1`)))
		assert.Len(t, g.unparsed, want, account)
		assert.Empty(t, g.events)
	}
}
