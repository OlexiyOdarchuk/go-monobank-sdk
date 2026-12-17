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

	assert.Equal(t, []string{mine, callbackBody, notJSON, newType, newTypeAcc, noType}, got)
	assert.Equal(t, []string{other, noAcc, nullData}, others)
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
