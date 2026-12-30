package webhook

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
)

// errLog collects OnError calls.
type errLog struct {
	mu   sync.Mutex
	errs []error
}

func (l *errLog) add(err error) {
	l.mu.Lock()
	l.errs = append(l.errs, err)
	l.mu.Unlock()
}

func (l *errLog) all() []error {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]error(nil), l.errs...)
}

func realKey(t *testing.T) *bank.ServerKey {
	t.Helper()

	return &bank.ServerKey{ID: testServerKeyID, PubKey: testServerPubKey(t)}
}

func TestNewHandler_doesNoIO(t *testing.T) {
	prov := &fakeKeyProvider{key: realKey(t)}
	h, err := NewHandler(context.Background(), Options{
		Keys:         prov,
		MaxBodyBytes: 64,
		OnEvent:      func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	assert.Equal(t, "", h.KeyID(), "no key before the first POST")

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/webhook", http.NoBody))
	assert.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/webhook", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w = httptest.NewRecorder()
	unsigned := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{}`))
	h.ServeHTTP(w, unsigned)
	assert.Equal(t, http.StatusUnauthorized, w.Code, "missing X-Sign")

	w = httptest.NewRecorder()
	h.ServeHTTP(w, signedPOST(strings.Repeat("x", 65), testWebhookSign, testServerKeyID))
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	assert.Equal(t, int32(0), prov.calls.Load(), "none of the above needs the key")
}

func TestHandler_lazyLoadOnFirstPOST(t *testing.T) {
	prov := &fakeKeyProvider{key: realKey(t)}
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)

	for range 3 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, validPOST())
		assert.Equal(t, http.StatusOK, w.Code)
	}
	assert.Equal(t, int32(1), prov.calls.Load())
	assert.Equal(t, testServerKeyID, h.KeyID())
}

func TestHandler_lazyLoadSharedByConcurrentFirstRequests(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	prov := funcKeyProvider(func(context.Context) (*bank.ServerKey, error) {
		calls.Add(1)
		<-release

		return realKey(t), nil
	})
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	const n = 10
	waiting := make(chan struct{}, n)
	h.keys.OnWait = func() { waiting <- struct{}{} }

	done := make([]<-chan int, n)
	for i := range n {
		done[i] = serveAsync(h, validPOST())
	}
	for range n {
		<-waiting
	}
	close(release)
	for i := range n {
		assert.Equal(t, http.StatusOK, <-done[i])
	}
	assert.Equal(t, int32(1), calls.Load())
}

// A key fetched by the lazy load counts as a fresh refresh: the
// request that loaded it does not refetch on an X-Key-Id mismatch.
func TestHandler_lazyLoadCountsAsRefresh(t *testing.T) {
	prov := &fakeKeyProvider{key: &bank.ServerKey{ID: "other-id", PubKey: testServerPubKey(t)}}
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	h.keys.Now = clk.Now

	w := httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int32(1), prov.calls.Load())

	clk.Advance(keycache.RefreshInterval)
	h.ServeHTTP(httptest.NewRecorder(), validPOST())
	assert.Equal(t, int32(2), prov.calls.Load(), "a mismatch refreshes once the window has passed")
}

func TestHandler_keyUnavailable503WithBackoff(t *testing.T) {
	boom := errors.New("upstream down")
	prov := &fakeKeyProvider{err: boom}
	var log errLog
	called := false
	h, err := NewHandler(context.Background(), Options{
		Keys: prov,
		OnEvent: func(context.Context, *Response) error {
			called = true

			return nil
		},
		OnError: log.add,
	})
	require.NoError(t, err)
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	h.keys.Now = clk.Now

	w := httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Len(t, log.all(), 1)
	assert.ErrorIs(t, log.all()[0], boom)

	clk.Advance(keycache.FailureBackoff - time.Millisecond)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, int32(1), prov.calls.Load(), "no fetch inside the backoff")
	require.Len(t, log.all(), 2)
	assert.ErrorIs(t, log.all()[1], keycache.ErrBackoff)

	clk.Advance(time.Millisecond)
	prov.key, prov.err = realKey(t), nil
	w = httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int32(2), prov.calls.Load())
	assert.True(t, called)
}

func TestHandler_Warm(t *testing.T) {
	boom := errors.New("upstream down")
	prov := &fakeKeyProvider{err: boom}
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	h.keys.Now = (&fakeClock{now: time.Unix(1_000_000, 0)}).Now

	require.ErrorIs(t, h.Warm(context.Background()), boom)
	// Inside the failure backoff now; a request would not fetch, but
	// Warm is explicit and does.
	prov.key, prov.err = realKey(t), nil
	require.NoError(t, h.Warm(context.Background()))
	assert.Equal(t, int32(2), prov.calls.Load())
	assert.Equal(t, testServerKeyID, h.KeyID())

	require.NoError(t, h.Warm(context.Background()))
	assert.Equal(t, int32(2), prov.calls.Load(), "no-op once loaded")
}

func TestHandler_zeroValue(t *testing.T) {
	var h Handler

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/webhook", http.NoBody))
	assert.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)

	require.ErrorIs(t, h.Warm(context.Background()), ErrNilKeyProvider)
	assert.Equal(t, "", h.KeyID())
}

// ctxDeduper is a ContextDeduper over a MemoryDeduper with injectable
// failures. It records the context Add was called with.
type ctxDeduper struct {
	mem    *MemoryDeduper
	hasErr error
	addErr error

	mu        sync.Mutex
	addCtx    context.Context
	addCtxErr error // ctx.Err() at the time of the Add call
}

func newCtxDeduper() *ctxDeduper { return &ctxDeduper{mem: NewMemoryDeduper(8)} }

func (d *ctxDeduper) Has(_ context.Context, key string) (bool, error) {
	if d.hasErr != nil {
		return false, d.hasErr
	}

	return d.mem.Has(key), nil
}

func (d *ctxDeduper) Add(ctx context.Context, key string) error {
	d.mu.Lock()
	d.addCtx, d.addCtxErr = ctx, ctx.Err()
	d.mu.Unlock()
	if d.addErr != nil {
		return d.addErr
	}
	d.mem.Add(key)

	return nil
}

func TestNewHandler_dedupConflict(t *testing.T) {
	_, err := NewHandler(context.Background(), Options{
		Keys:         &fakeKeyProvider{},
		OnEvent:      func(context.Context, *Response) error { return nil },
		Dedup:        NewMemoryDeduper(8),
		DedupContext: newCtxDeduper(),
	})
	assert.ErrorIs(t, err, ErrDedupConflict)
}

func TestHandler_DedupContext(t *testing.T) {
	t.Run("duplicate skipped", func(t *testing.T) {
		var count atomic.Int32
		h, _ := newTestHandler(t, Options{
			DedupContext: newCtxDeduper(),
			OnEvent: func(context.Context, *Response) error {
				count.Add(1)

				return nil
			},
		})
		for range 2 {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, validPOST())
			assert.Equal(t, http.StatusOK, w.Code)
		}
		assert.Equal(t, int32(1), count.Load())
	})

	t.Run("Has error fails closed", func(t *testing.T) {
		storeDown := errors.New("store down")
		d := newCtxDeduper()
		d.hasErr = storeDown
		var log errLog
		called := false
		h, _ := newTestHandler(t, Options{
			DedupContext: d,
			OnEvent: func(context.Context, *Response) error {
				called = true

				return nil
			},
			OnError: log.add,
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, validPOST())
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.False(t, called, "OnEvent must not run when Has fails")
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], storeDown)
	})

	t.Run("Add error still acks", func(t *testing.T) {
		storeDown := errors.New("store down")
		d := newCtxDeduper()
		d.addErr = storeDown
		var log errLog
		h, _ := newTestHandler(t, Options{
			DedupContext: d,
			OnEvent:      func(context.Context, *Response) error { return nil },
			OnError:      log.add,
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, validPOST())
		assert.Equal(t, http.StatusOK, w.Code)
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], storeDown)
	})

	t.Run("Add survives the request ending", func(t *testing.T) {
		d := newCtxDeduper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h, _ := newTestHandler(t, Options{
			DedupContext: d,
			// The client hangs up while OnEvent runs.
			OnEvent: func(context.Context, *Response) error {
				cancel()

				return nil
			},
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, validPOST().WithContext(ctx))
		assert.Equal(t, http.StatusOK, w.Code)

		d.mu.Lock()
		addCtx, addCtxErr := d.addCtx, d.addCtxErr
		d.mu.Unlock()
		require.NotNil(t, addCtx)
		assert.NoError(t, addCtxErr, "Add must not see the request's cancellation")
		deadline, ok := addCtx.Deadline()
		assert.True(t, ok, "Add is bounded")
		assert.LessOrEqual(t, time.Until(deadline), dedupAddTimeout)
	})
}

// Per-id serialization applies to DedupContext as well.
func TestHandler_DedupContext_concurrentDuplicateRunsOnce(t *testing.T) {
	d := newDupHarnessWith(t, func() error { return nil }, newCtxDeduper())
	doneA := d.serve(validPOST())
	<-d.entered
	doneB := d.serve(validPOST())
	<-d.waiting
	close(d.release)

	assert.Equal(t, http.StatusOK, <-doneA)
	assert.Equal(t, http.StatusOK, <-doneB)
	assert.Equal(t, int32(1), d.count.Load())
}

// A failed Add must not let a waiting or later duplicate run OnEvent
// again in this process.
func TestHandler_DedupContext_addFailureDoesNotRerun(t *testing.T) {
	cd := newCtxDeduper()
	cd.addErr = errors.New("store down")
	d := newDupHarnessWith(t, func() error { return nil }, cd)
	doneA := d.serve(validPOST())
	recv(t, d.entered)
	doneB := d.serve(validPOST())
	recv(t, d.waiting)
	close(d.release)

	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, http.StatusOK, recv(t, d.serve(validPOST())), "a later delivery")
	assert.Equal(t, int32(1), d.count.Load())
}

// A fetch Warm started goes on until the caller's deadline, when that is
// later than the 60 s every fetch has.
func TestHandler_WarmUsesCallerDeadline(t *testing.T) {
	got := make(chan time.Time, 1)
	prov := funcKeyProvider(func(ctx context.Context) (*bank.ServerKey, error) {
		d, _ := ctx.Deadline()
		got <- d

		return realKey(t), nil
	})
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	want := time.Now().Add(2 * time.Minute)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	require.NoError(t, h.Warm(ctx))
	assert.True(t, want.Equal(recv(t, got)))
}

func TestBodyTimeoutDoesNotLockEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reports errLog
		var events atomic.Int32
		h, err := NewHandler(t.Context(), Options{
			Keys:    &fakeKeyProvider{key: realKey(t)},
			OnEvent: func(context.Context, *Response) error { events.Add(1); return nil },
			OnError: reports.add,
		})
		require.NoError(t, err)
		stalled := validPOST()
		reader, writer := io.Pipe()
		stalled.Body = reader
		w := httptest.NewRecorder()
		go h.ServeHTTP(w, stalled)
		synctest.Wait()
		ready := httptest.NewRecorder()
		h.ServeHTTP(ready, validPOST())
		require.Equal(t, 200, ready.Code)
		require.EqualValues(t, 1, events.Load())
		require.NoError(t, writer.CloseWithError(os.ErrDeadlineExceeded))
		synctest.Wait()
		require.Equal(t, 408, w.Code)
		require.Len(t, reports.all(), 1)
		require.ErrorIs(t, reports.all()[0], os.ErrDeadlineExceeded)
	})
}
