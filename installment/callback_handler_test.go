package installment

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The spec's callback example, signed with the sandbox secret (the
// vector monobank-rs checks too).
const (
	cbSecret    = "secret_98765432--123-123"
	cbBody      = `{"order_id":"fa4a8249-336e-4e6d-9b85-79bc8be62377","state":"IN_PROCESS","order_sub_state":"WAITING_FOR_STORE_CONFIRM"}`
	cbSignature = "CE1ALTdJn2dCaK6XWvxgcsOwVx8l5eB9n9gwnpwV4Bs="
	// cbFail is a later callback of the same order.
	cbFail = `{"order_id":"fa4a8249-336e-4e6d-9b85-79bc8be62377","state":"FAIL","order_sub_state":"REJECTED_BY_STORE"}`
	// cbOther is a callback of another order.
	cbOther = `{"order_id":"0b1c2d3e-0000-4000-8000-000000000001","state":"FAIL","order_sub_state":"CLIENT_PUSH_TIMEOUT"}`
)

type cbCtxKey struct{}

func cbClient(t *testing.T) *Client {
	t.Helper()
	c, err := New("test_store_with_confirm", cbSecret)
	require.NoError(t, err)

	return c
}

func cbRequest(ctx context.Context, body, signature string) *http.Request {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/installment/callback", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set(HeaderSignature, signature)
	}

	return req
}

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// errorLog collects what the handler passes to OnError.
type errorLog struct {
	mu   sync.Mutex
	errs []error
}

func (l *errorLog) add(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errs = append(l.errs, err)
}

func (l *errorLog) all() []error {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]error(nil), l.errs...)
}

func TestNewCallbackHandler_requiresClientAndOnEvent(t *testing.T) {
	onEvent := func(context.Context, *OrderStateInfo) error { return nil }

	_, err := NewCallbackHandler(CallbackHandlerOptions{OnEvent: onEvent})
	require.ErrorIs(t, err, ErrNilClient)

	_, err = NewCallbackHandler(CallbackHandlerOptions{Client: &Client{}, OnEvent: onEvent})
	require.ErrorIs(t, err, ErrEmptySecret, "a client not built by New has no secret to verify with")

	_, err = NewCallbackHandler(CallbackHandlerOptions{Client: cbClient(t)})
	require.ErrorIs(t, err, ErrNilOnEvent)
}

func TestCallbackHandler_signedCallbackRunsOnEvent(t *testing.T) {
	var got *OrderStateInfo
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t),
		OnEvent: func(ctx context.Context, info *OrderStateInfo) error {
			got = info
			assert.Equal(t, "v", ctx.Value(cbCtxKey{}), "OnEvent's ctx keeps the request's values")

			return nil
		},
	})
	require.NoError(t, err)

	ctx := context.WithValue(context.Background(), cbCtxKey{}, "v")
	rec := serve(h, cbRequest(ctx, cbBody, cbSignature))

	assert.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, got)
	assert.Equal(t, "fa4a8249-336e-4e6d-9b85-79bc8be62377", got.OrderID)
	assert.Equal(t, StateInProcess, got.State)
	assert.Equal(t, SubWaitingForStoreConfirm, got.OrderSubState)
	assert.Equal(t, 0, h.inflight.Len())
}

func TestCallbackHandler_unsignedOrBadSignatureIs401(t *testing.T) {
	other, err := New("store", "another secret")
	require.NoError(t, err)
	tests := map[string]struct {
		body, signature string
		want            error
	}{
		"no signature":       {cbBody, "", ErrCallbackBadLength},
		"wrong length":       {cbBody, cbSignature[:43], ErrCallbackBadLength},
		"another body":       {cbFail, cbSignature, ErrCallbackSignatureMismatch},
		"another secret":     {cbBody, other.Sign([]byte(cbBody)), ErrCallbackSignatureMismatch},
		"signature not body": {cbBody, strings.Repeat("A", 43) + "=", ErrCallbackSignatureMismatch},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var log errorLog
			ran := false
			h, err := NewCallbackHandler(CallbackHandlerOptions{
				Client: cbClient(t),
				OnEvent: func(context.Context, *OrderStateInfo) error {
					ran = true

					return nil
				},
				OnError: log.add,
			})
			require.NoError(t, err)

			rec := serve(h, cbRequest(context.Background(), tc.body, tc.signature))

			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.False(t, ran, "OnEvent ran for a callback that did not verify")
			errs := log.all()
			require.Len(t, errs, 1)
			assert.ErrorIs(t, errs[0], tc.want)
		})
	}
}

func TestCallbackHandler_tooLargeBodyIs413(t *testing.T) {
	var log errorLog
	ran := false
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t),
		OnEvent: func(context.Context, *OrderStateInfo) error {
			ran = true

			return nil
		},
		OnError:      log.add,
		MaxBodyBytes: int64(len(cbBody) - 1),
	})
	require.NoError(t, err)

	rec := serve(h, cbRequest(context.Background(), cbBody, cbSignature))

	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.False(t, ran)
	errs := log.all()
	require.Len(t, errs, 1)
	_, ok := errors.AsType[*http.MaxBytesError](errs[0])
	assert.True(t, ok, "OnError gets *http.MaxBytesError, got %v", errs[0])
}

func TestCallbackHandler_defaultBodyLimit(t *testing.T) {
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client:  cbClient(t),
		OnEvent: func(context.Context, *OrderStateInfo) error { return nil },
	})
	require.NoError(t, err)
	assert.Equal(t, int64(DefaultCallbackMaxBodyBytes), h.maxBody)

	big := strings.Repeat(" ", DefaultCallbackMaxBodyBytes) + cbBody
	rec := serve(h, cbRequest(context.Background(), big, cbSignature))
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestCallbackHandler_onEventErrorIs500(t *testing.T) {
	var log errorLog
	failed := errors.New("database is down")
	runs := 0
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t),
		OnEvent: func(context.Context, *OrderStateInfo) error {
			runs++
			if runs == 1 {
				return failed
			}

			return nil
		},
		OnError: log.add,
	})
	require.NoError(t, err)

	assert.Equal(t, http.StatusInternalServerError, serve(h, cbRequest(context.Background(), cbBody, cbSignature)).Code)
	// The same callback sent again runs OnEvent again.
	assert.Equal(t, http.StatusOK, serve(h, cbRequest(context.Background(), cbBody, cbSignature)).Code)
	assert.Equal(t, 2, runs)
	errs := log.all()
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], failed)
}

func TestCallbackHandler_signedBodyThatIsNoCallbackIs400(t *testing.T) {
	c := cbClient(t)
	for name, body := range map[string]string{
		"not JSON":      `{"order_id": SECRET-VALUE`,
		"no order_id":   `{"state":"FAIL","order_sub_state":"FAIL"}`,
		"no state":      `{"order_id":"fa4a8249-336e-4e6d-9b85-79bc8be62377"}`,
		"wrong type":    `{"order_id":424242424242,"state":"FAIL"}`,
		"empty object":  `{}`,
		"empty body":    ``,
		"JSON null":     `null`,
		"array of them": `[` + cbBody + `]`,
	} {
		t.Run(name, func(t *testing.T) {
			var log errorLog
			ran := false
			h, err := NewCallbackHandler(CallbackHandlerOptions{
				Client: c,
				OnEvent: func(context.Context, *OrderStateInfo) error {
					ran = true

					return nil
				},
				OnError: log.add,
			})
			require.NoError(t, err)

			rec := serve(h, cbRequest(context.Background(), body, c.Sign([]byte(body))))

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.False(t, ran)
			errs := log.all()
			require.Len(t, errs, 1)
			assert.ErrorIs(t, errs[0], ErrIncompleteResponse)
			assert.NotContains(t, errs[0].Error(), "SECRET")
			assert.NotContains(t, errs[0].Error(), "424242424242")
		})
	}
}

func TestCallbackHandler_otherMethodsAre405(t *testing.T) {
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client:  cbClient(t),
		OnEvent: func(context.Context, *OrderStateInfo) error { return nil },
	})
	require.NoError(t, err)

	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut} {
		rec := serve(h, httptest.NewRequest(method, "/installment/callback", http.NoBody))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, method)
	}
}

func TestCallbackHandler_zeroValueIs503(t *testing.T) {
	var h CallbackHandler
	rec := serve(&h, cbRequest(context.Background(), cbBody, cbSignature))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestCallbackHandler_onEventOutlivesTheRequest(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var ctxErr error
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t),
		OnEvent: func(ctx context.Context, _ *OrderStateInfo) error {
			close(entered)
			<-release
			ctxErr = ctx.Err()
			dl, ok := ctx.Deadline()
			assert.True(t, ok)
			assert.InDelta(t, defaultCallbackEventTimeout.Seconds(), time.Until(dl).Seconds(), 1)

			return ctx.Err()
		},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- serve(h, cbRequest(ctx, cbBody, cbSignature)).Code }()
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

func TestCallbackHandler_eventTimeoutEndsOnEventsContext(t *testing.T) {
	var log errorLog
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client:       cbClient(t),
		EventTimeout: 20 * time.Millisecond,
		OnEvent: func(ctx context.Context, _ *OrderStateInfo) error {
			<-ctx.Done()

			return ctx.Err()
		},
		OnError: log.add,
	})
	require.NoError(t, err)

	rec := serve(h, cbRequest(context.Background(), cbBody, cbSignature))

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	errs := log.all()
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], context.DeadlineExceeded)
}

// serialRun is a handler whose OnEvent reports each body it starts on
// and then waits to be released.
type serialRun struct {
	h       *CallbackHandler
	entered chan string
	release chan struct{}
	waiting chan string
	log     errorLog

	mu        sync.Mutex
	running   int
	maxAtOnce int
}

func newSerialRun(t *testing.T) *serialRun {
	t.Helper()
	s := &serialRun{
		entered: make(chan string, 4),
		release: make(chan struct{}),
		waiting: make(chan string, 4),
	}
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t),
		OnEvent: func(_ context.Context, info *OrderStateInfo) error {
			s.mu.Lock()
			s.running++
			s.maxAtOnce = max(s.maxAtOnce, s.running)
			s.mu.Unlock()
			defer func() {
				s.mu.Lock()
				s.running--
				s.mu.Unlock()
			}()
			s.entered <- string(info.State) + "/" + string(info.OrderSubState) + " " + info.OrderID
			<-s.release

			return nil
		},
		OnError: s.log.add,
	})
	require.NoError(t, err)
	h.inflight.OnWait = func(key string) { s.waiting <- key }
	s.h = h

	return s
}

func (s *serialRun) post(ctx context.Context, c *Client, body string) <-chan int {
	done := make(chan int, 1)
	go func() { done <- serve(s.h, cbRequest(ctx, body, c.Sign([]byte(body)))).Code }()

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

func TestCallbackHandler_callbacksOfOneOrderRunOneAtATime(t *testing.T) {
	s := newSerialRun(t)
	c := cbClient(t)
	first := s.post(context.Background(), c, cbBody)
	recv(t, s.entered, "the first OnEvent")

	second := s.post(context.Background(), c, cbFail)
	assert.Equal(t, "fa4a8249-336e-4e6d-9b85-79bc8be62377", recv(t, s.waiting, "the second callback to wait"))
	select {
	case got := <-s.entered:
		t.Fatalf("OnEvent ran alongside the first callback of the order for %s", got)
	case <-time.After(50 * time.Millisecond):
	}

	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
	assert.Equal(t, "FAIL/REJECTED_BY_STORE fa4a8249-336e-4e6d-9b85-79bc8be62377", recv(t, s.entered, "the second OnEvent"))
	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, second, "the second answer"))

	assert.Equal(t, 1, s.maxAtOnce)
	assert.Equal(t, 0, s.h.inflight.Len(), "no per-order state left behind")
}

func TestCallbackHandler_callbacksOfOtherOrdersDoNotWait(t *testing.T) {
	s := newSerialRun(t)
	c := cbClient(t)
	first := s.post(context.Background(), c, cbBody)
	recv(t, s.entered, "the first OnEvent")

	other := s.post(context.Background(), c, cbOther)
	recv(t, s.entered, "the other order's OnEvent")
	s.release <- struct{}{}
	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
	assert.Equal(t, http.StatusOK, recv(t, other, "the other answer"))
	assert.Equal(t, 2, s.maxAtOnce)
	assert.Empty(t, s.waiting)
}

// A callback whose request ends while it waits is answered 503 without
// OnEvent.
func TestCallbackHandler_waitingCallbackWhoseRequestEndsIs503(t *testing.T) {
	s := newSerialRun(t)
	c := cbClient(t)
	first := s.post(context.Background(), c, cbBody)
	recv(t, s.entered, "the first OnEvent")

	ctx, cancel := context.WithCancel(context.Background())
	again := s.post(ctx, c, cbBody)
	recv(t, s.waiting, "the second callback to wait")
	cancel()
	assert.Equal(t, http.StatusServiceUnavailable, recv(t, again, "the second answer"))

	s.release <- struct{}{}
	assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
	assert.Empty(t, s.entered, "the second callback did not run OnEvent")
	errs := s.log.all()
	require.Len(t, errs, 1)
	assert.ErrorIs(t, errs[0], context.Canceled)
	assert.Equal(t, 0, s.h.inflight.Len())
}

// A panicking OnEvent still releases the order.
func TestCallbackHandler_panickingOnEventReleasesTheOrder(t *testing.T) {
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client:  cbClient(t),
		OnEvent: func(context.Context, *OrderStateInfo) error { panic("boom") },
	})
	require.NoError(t, err)

	assert.Panics(t, func() { serve(h, cbRequest(context.Background(), cbBody, cbSignature)) })
	assert.Equal(t, 0, h.inflight.Len())
}
