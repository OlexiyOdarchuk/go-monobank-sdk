package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

type ctxKey struct{}

func TestNewBankRequestHandler_invalidAccounts(t *testing.T) {
	onRequest := func(context.Context, []byte) error { return nil }
	for name, ids := range map[string][]string{
		"empty list": {},
		"empty id":   {"acc", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewBankRequestHandler(BankRequestOptions{Keys: &fakeKeys{}, OnRequest: onRequest, Accounts: ids})
			assert.ErrorIs(t, err, ErrInvalidAccounts)
		})
	}
}

func TestBankRequestHandler_Accounts(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	const (
		mine     = `{"type":"StatementItem","data":{"account":"mine","statementItem":{"id":"op-1"}}}`
		other    = `{"type":"StatementItem","data":{"account":"other","statementItem":{"id":"op-2"}}}`
		noAcc    = `{"type":"StatementItem","data":{"statementItem":{"id":"op-3"}}}`
		nullData = `{"type":"StatementItem","data":null}`
		notJSON  = `not json`
		// Event types the SDK does not know pass, with or without an account.
		newType    = `{"type":"SomethingNew","data":{"id":"x"}}`
		newTypeAcc = `{"type":"SomethingNew","data":{"account":"other"}}`
		noType     = `{"data":{"account":"other"}}`
	)
	ids := []string{"mine"}
	var mu sync.Mutex
	var got, others []string
	h, err := NewBankRequestHandler(BankRequestOptions{
		Keys:     &fakeKeys{keys: []*bank.ServerKey{b.key}},
		Accounts: ids,
		OnRequest: func(_ context.Context, body []byte) error {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, string(body))

			return nil
		},
		OnOtherAccount: func(_ context.Context, body []byte) {
			mu.Lock()
			defer mu.Unlock()
			others = append(others, string(body))
		},
	})
	require.NoError(t, err)
	ids[0] = "x" // the handler keeps its own copy

	post := func(body, sign string) int {
		req := httptest.NewRequest(http.MethodPost, "/mono/corp", strings.NewReader(body))
		req.Header.Set("X-Key-Id", testBankKeyID)
		req.Header.Set("X-Sign", sign)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		return rec.Code
	}
	for _, body := range []string{mine, other, noAcc, callbackBody, nullData, notJSON, newType, newTypeAcc, noType} {
		assert.Equal(t, http.StatusOK, post(body, b.sign([]byte(body))), body)
	}
	assert.Equal(t, http.StatusUnauthorized, post(other, b.sign([]byte(mine))), "the filter runs after the signature")

	assert.Equal(t, []string{mine, noAcc, callbackBody, nullData, notJSON, newType, newTypeAcc, noType}, got)
	assert.Equal(t, []string{other}, others)
}

// OnRequest must finish when the request ends while it runs, keep the
// request's values and be bounded by EventTimeout.
func TestBankRequestHandler_OnRequestOutlivesRequest(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	entered, release := make(chan struct{}), make(chan struct{})
	var ctxErr error
	h, err := NewBankRequestHandler(BankRequestOptions{
		Keys: &fakeKeys{keys: []*bank.ServerKey{b.key}},
		OnRequest: func(ctx context.Context, _ []byte) error {
			close(entered)
			<-release
			ctxErr = ctx.Err()
			assert.Equal(t, "v", ctx.Value(ctxKey{}))
			dl, ok := ctx.Deadline()
			assert.True(t, ok)
			assert.InDelta(t, defaultBankRequestEventTimeout.Seconds(), time.Until(dl).Seconds(), 1)

			return ctx.Err()
		},
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "v"))
	req := httptest.NewRequest(http.MethodPost, "/mono/corp", strings.NewReader(callbackBody)).WithContext(ctx)
	req.Header.Set("X-Key-Id", testBankKeyID)
	req.Header.Set("X-Sign", b.sign([]byte(callbackBody)))
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		done <- rec.Code
	}()
	<-entered
	cancel()
	close(release)

	select {
	case code := <-done:
		assert.Equal(t, http.StatusOK, code)
	case <-time.After(10 * time.Second):
		t.Fatal("the request did not finish")
	}
	assert.NoError(t, ctxErr)
}

func TestBankRequestHandler_EventTimeout(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	var reported error
	h, err := NewBankRequestHandler(BankRequestOptions{
		Keys:         &fakeKeys{keys: []*bank.ServerKey{b.key}},
		EventTimeout: 20 * time.Millisecond,
		OnRequest: func(ctx context.Context, _ []byte) error {
			<-ctx.Done()

			return ctx.Err()
		},
		OnError: func(err error) { reported = err },
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/mono/corp", strings.NewReader(callbackBody))
	req.Header.Set("X-Key-Id", testBankKeyID)
	req.Header.Set("X-Sign", b.sign([]byte(callbackBody)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.ErrorIs(t, reported, context.DeadlineExceeded)
}

// serialRun is a handler whose OnRequest blocks on release and counts
// how many calls run at once.
type serialRun struct {
	h       *BankRequestHandler
	b       bankSigner
	entered chan string
	release chan struct{}
	waiting chan struct{}

	mu        sync.Mutex
	running   int
	maxAtOnce int
	errs      []error
}

func newSerialRun(t *testing.T, noDedup bool) *serialRun {
	t.Helper()
	s := &serialRun{
		b:       newBankSigner(t, testBankKeyID),
		entered: make(chan string, 8),
		release: make(chan struct{}),
		waiting: make(chan struct{}, 8),
	}
	h, err := NewBankRequestHandler(BankRequestOptions{
		Keys:    &fakeKeys{keys: []*bank.ServerKey{s.b.key}},
		NoDedup: noDedup,
		OnRequest: func(_ context.Context, body []byte) error {
			s.mu.Lock()
			s.running++
			s.maxAtOnce = max(s.maxAtOnce, s.running)
			s.mu.Unlock()
			s.entered <- string(body)
			<-s.release
			s.mu.Lock()
			s.running--
			s.mu.Unlock()

			return nil
		},
		OnError: func(err error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.errs = append(s.errs, err)
		},
	})
	require.NoError(t, err)
	h.inflight.OnWait = func(string) { s.waiting <- struct{}{} }
	s.h = h

	return s
}

// post serves body on ctx in a goroutine and returns the channel its
// status arrives on.
func (s *serialRun) post(ctx context.Context, body string) <-chan int {
	req := httptest.NewRequest(http.MethodPost, "/mono/corp", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("X-Key-Id", testBankKeyID)
	req.Header.Set("X-Sign", s.b.sign([]byte(body)))
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		done <- rec.Code
	}()

	return done
}

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)

		var zero T

		return zero
	}
}

const (
	eventOp1      = `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"op-1"}}}`
	eventOp1Retry = `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"op-1","amount":-100}}}`
)

// A retry of an event that arrives while OnRequest runs for the first
// delivery waits for it, then runs OnRequest itself, with deduplication
// off.
func TestBankRequestHandler_serializesSameEvent(t *testing.T) {
	s := newSerialRun(t, true)
	first := s.post(context.Background(), eventOp1)
	assert.Equal(t, eventOp1, recv(t, s.entered, "the first OnRequest"))

	retry := s.post(context.Background(), eventOp1Retry)
	recv(t, s.waiting, "the retry to wait")
	select {
	case body := <-s.entered:
		t.Fatalf("OnRequest ran alongside the first delivery for %s", body)
	case <-time.After(50 * time.Millisecond):
	}

	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
	assert.Equal(t, eventOp1Retry, recv(t, s.entered, "the retry's OnRequest"))
	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, retry, "the retry's answer"))

	assert.Equal(t, 1, s.maxAtOnce)
	assert.Equal(t, 0, s.h.inflight.Len(), "no per-id state left behind")
}

// With a deduper the waiting retry finds the first delivery recorded.
func TestBankRequestHandler_waitingRetryIsRecognised(t *testing.T) {
	s := newSerialRun(t, false)
	first := s.post(context.Background(), eventOp1)
	recv(t, s.entered, "the first OnRequest")
	retry := s.post(context.Background(), eventOp1Retry)
	recv(t, s.waiting, "the retry to wait")
	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
	assert.Equal(t, http.StatusOK, recv(t, retry, "the retry's answer"))
	assert.Empty(t, s.entered, "the retry did not run OnRequest")
	assert.Equal(t, 0, s.h.inflight.Len())
}

// Only deliveries of one event wait for each other: another id, a
// monoKEP callback and an event without an id run alongside.
func TestBankRequestHandler_otherBodiesDoNotWait(t *testing.T) {
	for name, body := range map[string]string{
		"another id":    `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"op-2"}}}`,
		"callback":      callbackBody,
		"no id":         `{"type":"StatementItem","data":{"account":"acc","statementItem":{}}}`,
		"id not string": `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":1}}}`,
		"unknown type":  `{"type":"SomethingNew","data":{"statementItem":{"id":"op-1"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSerialRun(t, true)
			first := s.post(context.Background(), eventOp1)
			recv(t, s.entered, "the first OnRequest")

			other := s.post(context.Background(), body)
			assert.Equal(t, body, recv(t, s.entered, "the other OnRequest"))
			s.release <- struct{}{}
			s.release <- struct{}{}
			assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
			assert.Equal(t, http.StatusOK, recv(t, other, "the other answer"))
			assert.Equal(t, 2, s.maxAtOnce)
			assert.Empty(t, s.waiting)
		})
	}
}

// A retry whose request ends while it waits is answered 503 without
// OnRequest, so the bank delivers it again.
func TestBankRequestHandler_waitingRetryGivesUp(t *testing.T) {
	s := newSerialRun(t, true)
	first := s.post(context.Background(), eventOp1)
	recv(t, s.entered, "the first OnRequest")

	ctx, cancel := context.WithCancel(context.Background())
	retry := s.post(ctx, eventOp1Retry)
	recv(t, s.waiting, "the retry to wait")
	cancel()
	assert.Equal(t, http.StatusServiceUnavailable, recv(t, retry, "the retry's answer"))

	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
	assert.Empty(t, s.entered, "the retry did not run OnRequest")
	s.mu.Lock()
	errs := s.errs
	s.mu.Unlock()
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], context.Canceled)
	assert.Equal(t, 0, s.h.inflight.Len())
}

// A panicking OnRequest still releases the id.
func TestBankRequestHandler_panicReleasesEvent(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	h, err := NewBankRequestHandler(BankRequestOptions{
		Keys:      &fakeKeys{keys: []*bank.ServerKey{b.key}},
		OnRequest: func(context.Context, []byte) error { panic("boom") },
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/mono/corp", strings.NewReader(eventOp1))
	req.Header.Set("X-Key-Id", testBankKeyID)
	req.Header.Set("X-Sign", b.sign([]byte(eventOp1)))
	assert.Panics(t, func() { h.ServeHTTP(httptest.NewRecorder(), req) })
	assert.Equal(t, 0, h.inflight.Len())
}
