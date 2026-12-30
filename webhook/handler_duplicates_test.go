package webhook

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Of a key that comes twice OnEvent gets the last value alone, so a field of
// an earlier one does not make the event whole.
func TestHandler_repeatedItemDoesNotHideWhatIsMissing(t *testing.T) {
	const missingID = "data.statementItem.id: missing"
	event := func(rest string) string {
		return `{"type":"StatementItem","data":{"account":"mine","statementItem":{` + wholeItem + `}` + rest + `}`
	}
	for name, tc := range map[string]struct{ body, reason string }{
		"empty item":              {event(`,"statementItem":{}}`), missingID},
		"empty item, other case":  {event(`,"StatementItem":{}}`), missingID},
		"empty item, second data": {event(`},"data":{"statementItem":{}}`), missingID},
		"second data, other case": {event(`},"DATA":{"STATEMENTITEM":{}}`), missingID},
		"null item":               {event(`,"statementItem":null}`), "data.statementItem: missing"},
		"split between two": {`{"type":"StatementItem","data":{"account":"mine","statementItem":{"id":"tx","time":1},` +
			`"statementItem":{"amount":1,"currencyCode":980}}}`, missingID},
		"the last lacks the amount": {event(`,"statementItem":{"id":"tx","time":1,"currencyCode":980}}`),
			"data.statementItem.amount: missing"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, accounts := range [][]string{nil, {"mine"}} {
				g := &received{}
				post := g.overHTTP(t, Options{Accounts: accounts, OnUnparsed: g.onUnparsed})
				assert.Equal(t, http.StatusOK, post(tc.body))
				assert.Empty(t, g.events)
				require.Len(t, g.unparsed, 1)
				assert.Equal(t, tc.reason, g.unparsed[0].Reason)
				assert.Equal(t, tc.reason, Unparsed{Body: []byte(tc.body)}.reason())
			}
		})
	}

	// The last one is whole: that is what OnEvent gets.
	g := &received{}
	assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{})(
		`{"type":"StatementItem","data":{"statementItem":{},"statementItem":{`+wholeItem+`}}}`))
	require.Len(t, g.events, 1)
	assert.Equal(t, "tx", g.events[0].Data.Transaction.ID)
	assert.Equal(t, int64(-95000), g.events[0].Data.Transaction.Amount.Minor)
}

func TestHandler_blankIDIsMissing(t *testing.T) {
	g := &received{}
	assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{OnUnparsed: g.onUnparsed})(
		statementBody(`"account":"mine",`, `"id":"  \t","time":1,"amount":1,"currencyCode":980`)))
	assert.Empty(t, g.events)
	assert.Len(t, g.unparsed, 1)
}

// The relay gets what could be read of an incomplete event.
func TestHandler_incompleteEventIsRelayedAsRead(t *testing.T) {
	rl := &fakeRelay{}
	h := newRelayHandler(t, Options{Relay: rl, OnUnparsed: func(context.Context, *Unparsed) error { return nil }})
	assert.Equal(t, http.StatusOK, serve(h, freshPOST(t, statementBody(`"account":"mine",`, `"id":"tx","amount":1`))))
	require.Len(t, rl.forwarded(), 1)
	require.NotNil(t, rl.forwarded()[0].Event)
	assert.Equal(t, "mine", rl.forwarded()[0].Event.Data.AccountID)
}

// Repeated keys of a payment, and keys in another letter case, are read as
// personal.PaymentStatus reads them.
func TestHandler_paymentWithUnusualKeys(t *testing.T) {
	g := &received{}
	post := g.overHTTP(t, Options{OnPayment: g.onPayment, OnUnparsed: g.onUnparsed, OnUnknownEvent: g.onUnknown})
	assert.Equal(t, http.StatusOK, post(`{"PaymentID":"p","Status":"success","Amount":5,"CCY":980}`))
	require.Len(t, g.payments, 1)
	assert.Equal(t, "p", g.payments[0].PaymentID)
	assert.Equal(t, int64(5), g.payments[0].Amount.Minor)

	for _, body := range []string{
		`{"paymentId":"p","status":"success","amount":5,"ccy":980,"paymentId":""}`,
		`{"paymentId":"p","status":"success","amount":5,"ccy":980,"PAYMENTID":""}`,
		`{"paymentId":"p","status":"success","amount":5,"ccy":980,"status":null}`,
		`{"paymentId":"p","status":"success","amount":5,"ccy":980,"amount":null}`,
	} {
		g.unparsed = nil
		assert.Equal(t, http.StatusOK, post(body))
		assert.Len(t, g.unparsed, 1, body)
	}
	assert.Len(t, g.payments, 1)

	assert.Equal(t, http.StatusOK, post(`{"Type":"Future","paymentId":"p","status":"success","amount":5,"ccy":980}`))
	assert.Len(t, g.unknown, 1, "with a type it is an event")
	assert.Len(t, g.payments, 1)
}

// failingStore answers every call with err, or a claim with state.
type failingStore struct {
	state ClaimState
	err   error
	calls int
}

func (s *failingStore) Claim(context.Context, string) (ClaimState, error) {
	s.calls++

	return s.state, s.err
}
func (s *failingStore) Complete(context.Context, string) error { s.calls++; return s.err }
func (s *failingStore) Release(context.Context, string) error  { s.calls++; return s.err }

// Without OnUnknownEvent nobody can ask for the event again, so the store
// does not decide the answer.
func TestHandler_unknownTypeAnswerDoesNotDependOnTheStore(t *testing.T) {
	down := errors.New("store down")
	for name, tc := range map[string]struct {
		store failingStore
		calls int // Claim, and Complete for a claim that was acquired
		errs  int
	}{
		"down":          {failingStore{err: down}, 1, 1},
		"busy":          {failingStore{state: ClaimBusy}, 1, 1},
		"unknown state": {failingStore{state: 42}, 1, 1},
		"done":          {failingStore{state: ClaimDone}, 1, 0},
		"acquired":      {failingStore{state: ClaimAcquired}, 2, 0},
	} {
		t.Run(name, func(t *testing.T) {
			for _, body := range []string{futureEvent, paymentBody} {
				store := tc.store
				g := &received{}
				assert.Equal(t, http.StatusOK, g.overHTTP(t, Options{DedupClaim: &store})(body))
				assert.Zero(t, store.calls, "nothing to skip a repeat of")
				require.Len(t, g.errs, 1)
				require.ErrorIs(t, g.errs[0], ErrUnknownType)

				g = &received{}
				post := g.overHTTP(t, Options{DedupClaim: &store, OnUnknownType: g.onUnknownType})
				assert.Equal(t, http.StatusOK, post(body))
				assert.Equal(t, tc.calls, store.calls)
				assert.Len(t, g.errs, tc.errs)
				if name == "done" {
					assert.Empty(t, g.unknown)
				} else {
					assert.Equal(t, []string{body}, g.unknown)
				}
				if name == "down" {
					require.ErrorIs(t, g.errs[0], down)
				}
			}
		})
	}

	// OnUnknownEvent can: the event is not handled until the store answers.
	g := &received{}
	assert.Equal(t, http.StatusServiceUnavailable,
		g.overHTTP(t, Options{DedupClaim: &failingStore{err: down}, OnUnknownEvent: g.onUnknown})(futureEvent))
	assert.Empty(t, g.unknown)
}

// A claim that is not ours is not released when the function panics.
func TestHandler_unknownTypeReleasesOnlyItsOwnClaim(t *testing.T) {
	for state, want := range map[ClaimState]int{ClaimBusy: 1, ClaimAcquired: 2} {
		store := &failingStore{state: state}
		h := newRelayHandler(t, Options{DedupClaim: store, OnUnknownType: func(context.Context, []byte) { panic("down") }})
		assert.Panics(t, func() { serve(h, freshPOST(t, futureEvent)) })
		assert.Equal(t, want, store.calls, "Claim, and Release of a claim that was acquired")
	}
}
