package corporate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// The spec (v261113) tells to filter repeats out by statementItem.id.
func TestBankRequestHandler_deduplicatesByDefault(t *testing.T) {
	s := newCorpServer(t, BankRequestOptions{})
	s.fail = errors.New("queue down")
	assert.Equal(t, http.StatusInternalServerError, s.post(eventOp1))
	s.fail = nil
	assert.Equal(t, http.StatusOK, s.post(eventOp1), "a failed event runs again")
	assert.Equal(t, http.StatusOK, s.post(eventOp1))
	assert.Equal(t, http.StatusOK, s.post(eventOp1Retry), "the id is the key, not the body")
	assert.Equal(t, []string{eventOp1, eventOp1}, s.bodies)

	// Without an id the body is the key.
	noID := `{"type":"StatementItem","data":{"account":"acc","statementItem":{}}}`
	blankID := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"  "}}}`
	otherBlankID := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"  ","amount":1}}}`
	for _, body := range []string{noID, blankID, otherBlankID, `{"type":"New","data":{"x":1}}`, `{not json`} {
		before := len(s.bodies)
		assert.Equal(t, http.StatusOK, s.post(body))
		assert.Equal(t, http.StatusOK, s.post(body))
		assert.Len(t, s.bodies, before+1, body)
	}
	// Nothing in this one tells one event from the next.
	before := len(s.bodies)
	assert.Equal(t, http.StatusOK, s.post(`{"type":"Ping"}`))
	assert.Equal(t, http.StatusOK, s.post(`{"type":"Ping"}`))
	assert.Len(t, s.bodies, before+2)
}

func TestBankRequestHandler_NoDedup(t *testing.T) {
	s := newCorpServer(t, BankRequestOptions{NoDedup: true})
	for range 3 {
		assert.Equal(t, http.StatusOK, s.post(eventOp1))
	}
	assert.Len(t, s.bodies, 3)
}

func TestBankRequestHandler_Dedup(t *testing.T) {
	d := webhook.NewMemoryDeduper(8)
	s := newCorpServer(t, BankRequestOptions{Dedup: d})
	assert.Equal(t, http.StatusOK, s.post(eventOp1))
	assert.True(t, d.Has("bank-request|op-1"), "the key is statementItem.id with a prefix of the handler")
	d.Add("bank-request|op-2")
	assert.Equal(t, http.StatusOK, s.post(strings.ReplaceAll(eventOp1, "op-1", "op-2")))
	assert.Len(t, s.bodies, 1)
}

// storeDeduper is a ContextDeduper whose calls fail on demand; claimStore is
// the same as a ClaimDeduper.
type storeDeduper struct {
	mem                    *webhook.MemoryDeduper
	checkErr, recordErr    error
	releaseErr             error
	state                  webhook.ClaimState
	claims, done, released int
}

func (d *storeDeduper) Has(_ context.Context, key string) (bool, error) {
	return d.mem.Has(key), d.checkErr
}

func (d *storeDeduper) Add(_ context.Context, key string) error {
	if d.recordErr == nil {
		d.mem.Add(key)
	}

	return d.recordErr
}

type claimStore struct{ *storeDeduper }

func (d claimStore) Claim(context.Context, string) (webhook.ClaimState, error) {
	d.claims++

	return d.state, d.checkErr
}

func (d claimStore) Complete(ctx context.Context, _ string) error {
	d.done++

	return errors.Join(ctx.Err(), d.recordErr)
}

func (d claimStore) Release(ctx context.Context, _ string) error {
	d.released++

	return errors.Join(ctx.Err(), d.releaseErr)
}

func TestBankRequestHandler_DedupContext(t *testing.T) {
	down := errors.New("store down")
	d := &storeDeduper{mem: webhook.NewMemoryDeduper(8), checkErr: down}
	s := newCorpServer(t, BankRequestOptions{DedupContext: d})
	assert.Equal(t, http.StatusServiceUnavailable, s.post(eventOp1), "a store that cannot answer is not a new event")
	assert.Empty(t, s.bodies)
	require.Len(t, s.errs, 1)
	require.ErrorIs(t, s.errs[0], down)

	d.checkErr, d.recordErr = nil, down
	assert.Equal(t, http.StatusOK, s.post(eventOp1), "OnRequest succeeded")
	assert.Equal(t, http.StatusOK, s.post(eventOp1), "kept in memory")
	assert.Len(t, s.bodies, 1)
	require.Len(t, s.errs, 2)
	require.ErrorIs(t, s.errs[1], down)
}

func TestBankRequestHandler_DedupClaim(t *testing.T) {
	down := errors.New("store down")
	for name, tc := range map[string]struct {
		store                *storeDeduper
		fail                 error
		status               int
		runs, done, released int
		errs                 int
	}{
		"acquired":       {&storeDeduper{state: webhook.ClaimAcquired}, nil, 200, 1, 1, 0, 0},
		"failed":         {&storeDeduper{state: webhook.ClaimAcquired}, down, 500, 1, 0, 1, 1},
		"release fails":  {&storeDeduper{state: webhook.ClaimAcquired, releaseErr: down}, down, 500, 1, 0, 1, 2},
		"complete fails": {&storeDeduper{state: webhook.ClaimAcquired, recordErr: down}, nil, 200, 1, 1, 0, 1},
		"done":           {&storeDeduper{state: webhook.ClaimDone}, nil, 200, 0, 0, 0, 0},
		"busy":           {&storeDeduper{state: webhook.ClaimBusy}, nil, 503, 0, 0, 0, 1},
		"claim fails":    {&storeDeduper{state: webhook.ClaimAcquired, checkErr: down}, nil, 503, 0, 0, 0, 1},
		"unknown state":  {&storeDeduper{}, nil, 500, 0, 0, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newCorpServer(t, BankRequestOptions{DedupClaim: claimStore{tc.store}})
			s.fail = tc.fail
			assert.Equal(t, tc.status, s.post(eventOp1))
			assert.Len(t, s.bodies, tc.runs)
			assert.Equal(t, 1, tc.store.claims)
			assert.Equal(t, tc.done, tc.store.done)
			assert.Equal(t, tc.released, tc.store.released)
			assert.Len(t, s.errs, tc.errs)
		})
	}
}

func TestNewBankRequestHandler_dedupConflict(t *testing.T) {
	mem := webhook.NewMemoryDeduper(8)
	for name, opts := range map[string]BankRequestOptions{
		"Dedup and NoDedup":           {Dedup: mem, NoDedup: true},
		"Dedup and DedupContext":      {Dedup: mem, DedupContext: &storeDeduper{}},
		"DedupContext and DedupClaim": {DedupContext: &storeDeduper{}, DedupClaim: claimStore{}},
	} {
		t.Run(name, func(t *testing.T) {
			opts.Keys = &fakeKeys{}
			opts.OnRequest = func(context.Context, []byte) error { return nil }
			_, err := NewBankRequestHandler(opts)
			require.ErrorIs(t, err, ErrDedupConflict)
		})
	}
}

// The deduper is asked only after the signature: a request that does not
// verify leaves nothing in it, and the genuine one still runs.
func TestBankRequestHandler_forgedRequestLeavesNoKey(t *testing.T) {
	d := &storeDeduper{state: webhook.ClaimAcquired}
	s := newCorpServer(t, BankRequestOptions{DedupClaim: claimStore{d}})
	for name, sign := range s.forgeries(eventOp1) {
		s.send(eventOp1, sign)
		assert.Zero(t, d.claims, name)
	}
	assert.Equal(t, http.StatusOK, s.post(eventOp1))
	assert.Len(t, s.bodies, 1)
	assert.Equal(t, 1, d.claims)
}

// An OnRequest that used EventTimeout up is still recorded: the store has a
// time limit of its own. One that panics releases the key.
func TestBankRequestHandler_recordAfterTheTimeoutAndPanic(t *testing.T) {
	d := &storeDeduper{state: webhook.ClaimAcquired}
	b := newBankSigner(t, testBankKeyID)
	var errs []error
	broken := false
	h, err := NewBankRequestHandler(BankRequestOptions{
		Keys:         &fakeKeys{keys: []*bank.ServerKey{b.key}},
		DedupClaim:   claimStore{d},
		EventTimeout: time.Millisecond,
		OnError:      func(err error) { errs = append(errs, err) },
		OnRequest: func(ctx context.Context, _ []byte) error {
			if broken {
				panic("broken")
			}
			<-ctx.Done()

			return nil
		},
	})
	require.NoError(t, err)
	serve := func() int {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(eventOp1))
		r.Header.Set("X-Key-Id", testBankKeyID)
		r.Header.Set("X-Sign", b.sign([]byte(eventOp1)))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		return w.Code
	}
	assert.Equal(t, http.StatusOK, serve())
	assert.Equal(t, 1, d.done)
	assert.Empty(t, errs)

	broken = true
	assert.PanicsWithValue(t, "broken", func() { serve() })
	assert.Equal(t, 1, d.released)
	assert.Equal(t, 0, h.inflight.Len())
}

// webhook.Handler and BankRequestHandler hand an event to different functions,
// so with one store each of them handles it once.
func TestBankRequestHandler_sharesAStoreWithWebhookHandler(t *testing.T) {
	const whole = `{"type":"StatementItem","data":{"account":"acc","statementItem":` +
		`{"id":"op-1","time":1554466347,"amount":1,"currencyCode":980}}}`
	d := webhook.NewMemoryDeduper(8)
	s := newCorpServer(t, BankRequestOptions{Dedup: d})
	events, unparsed := 0, 0
	other, err := webhook.NewHandler(t.Context(), webhook.Options{
		Keys: &fakeKeys{keys: []*bank.ServerKey{s.b.key}}, Dedup: d,
		OnEvent:    func(context.Context, *webhook.Response) error { events++; return nil },
		OnUnparsed: func(context.Context, *webhook.Unparsed) error { unparsed++; return nil },
	})
	require.NoError(t, err)
	for range 2 {
		for _, body := range []string{whole, `{"type":"StatementItem","data":{}}`} {
			assert.Equal(t, http.StatusOK, s.post(body))
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			r.Header.Set("X-Key-Id", testBankKeyID)
			r.Header.Set("X-Sign", s.b.sign([]byte(body)))
			rec := httptest.NewRecorder()
			other.ServeHTTP(rec, r)
			assert.Equal(t, http.StatusOK, rec.Code)
		}
	}
	assert.Len(t, s.bodies, 2)
	assert.Equal(t, 1, events)
	assert.Equal(t, 1, unparsed)
}
