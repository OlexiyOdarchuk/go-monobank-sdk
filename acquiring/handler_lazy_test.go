package acquiring

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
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

// switchProvider serves a key or an error, both settable between
// requests, and counts calls.
type switchProvider struct {
	mu    sync.Mutex
	key   *ServerKey
	err   error
	calls atomic.Int32
}

func (p *switchProvider) set(key *ServerKey, err error) {
	p.mu.Lock()
	p.key, p.err = key, err
	p.mu.Unlock()
}

func (p *switchProvider) PubKey(context.Context) (*ServerKey, error) {
	p.calls.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.key, p.err
}

func TestNewWebhookHandler_doesNoIO(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	prov := &switchProvider{key: keyOf(signer)}
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys: prov, OnEvent: nopOnEvent, MaxBodyBytes: 512,
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/webhook", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/webhook", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(testBody(t, signer))))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "missing X-Sign")

	w = httptest.NewRecorder()
	h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", bytes.Repeat([]byte("x"), 513)))
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	assert.Equal(t, int32(0), prov.calls.Load(), "none of the above needs the key")

	w = httptest.NewRecorder()
	h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", testBody(t, signer)))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int32(1), prov.calls.Load(), "first signed POST loads the key")
}

func TestWebhookHandler_lazyLoadSharedByConcurrentFirstRequests(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	release := make(chan struct{})
	var calls atomic.Int32
	prov := funcPubKeyProvider(func(context.Context) (*ServerKey, error) {
		calls.Add(1)
		<-release

		return keyOf(signer), nil
	})
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	const n = 10
	waiting := make(chan struct{}, n)
	h.keys.OnWait = func() { waiting <- struct{}{} }

	body := testBody(t, signer)
	done := make([]<-chan int, n)
	for i := range n {
		done[i] = serveAsync(h, signer.Request(t, http.MethodPost, "/webhook", body))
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

// A key fetched by the lazy load counts as a fresh refresh: a bad
// signature on the request that loaded it does not refetch.
func TestWebhookHandler_lazyLoadCountsAsRefresh(t *testing.T) {
	cached := monobanktest.NewAcquiringWebhookSigner(t)
	other := monobanktest.NewAcquiringWebhookSigner(t)
	prov := &switchProvider{key: keyOf(cached)}
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	h.keys.Now = clk.Now

	body := testBody(t, other)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, other.Request(t, http.MethodPost, "/webhook", body))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, int32(1), prov.calls.Load())

	clk.Advance(keycache.RefreshInterval)
	h.ServeHTTP(httptest.NewRecorder(), other.Request(t, http.MethodPost, "/webhook", body))
	assert.Equal(t, int32(2), prov.calls.Load(), "a bad signature refreshes once the window has passed")
}

func TestWebhookHandler_keyUnavailable503WithBackoff(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	boom := errors.New("upstream down")
	prov := &switchProvider{err: boom}
	var log errLog
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys: prov, OnEvent: nopOnEvent, OnError: log.add,
	})
	require.NoError(t, err)
	clk := &fakeClock{now: time.Unix(1_000_000, 0)}
	h.keys.Now = clk.Now

	body := testBody(t, signer)
	post := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))

		return w.Code
	}
	assert.Equal(t, http.StatusServiceUnavailable, post())
	require.Len(t, log.all(), 1)
	assert.ErrorIs(t, log.all()[0], boom)

	clk.Advance(keycache.FailureBackoff - time.Millisecond)
	assert.Equal(t, http.StatusServiceUnavailable, post())
	assert.Equal(t, int32(1), prov.calls.Load(), "no fetch inside the backoff")
	require.Len(t, log.all(), 2)
	assert.ErrorIs(t, log.all()[1], keycache.ErrBackoff)

	clk.Advance(time.Millisecond)
	prov.set(keyOf(signer), nil)
	assert.Equal(t, http.StatusOK, post())
	assert.Equal(t, int32(2), prov.calls.Load())
}

func TestWebhookHandler_Warm(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	boom := errors.New("upstream down")
	prov := &switchProvider{err: boom}
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	h.keys.Now = (&fakeClock{now: time.Unix(1_000_000, 0)}).Now

	require.ErrorIs(t, h.Warm(context.Background()), boom)
	// Inside the failure backoff now; Warm is explicit and still fetches.
	prov.set(keyOf(signer), nil)
	require.NoError(t, h.Warm(context.Background()))
	assert.Equal(t, int32(2), prov.calls.Load())

	require.NoError(t, h.Warm(context.Background()))
	assert.Equal(t, int32(2), prov.calls.Load(), "no-op once loaded")

	// An unparsable key is a fetch error too.
	h2, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys: &switchProvider{key: &ServerKey{Key: "not a key"}}, OnEvent: nopOnEvent,
	})
	require.NoError(t, err)
	require.ErrorIs(t, h2.Warm(context.Background()), ErrInvalidPubKey)
}

func TestWebhookHandler_zeroValue(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	var h WebhookHandler

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/webhook", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", testBody(t, signer)))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)

	require.ErrorIs(t, h.Warm(context.Background()), ErrNilKeyProvider)
}

// ctxDeduper is a ContextDeduper over a MemoryDeduper with injectable
// failures. It records ctx.Err() at the time of the Add call.
type ctxDeduper struct {
	mem    *MemoryDeduper
	hasErr error
	addErr error

	mu          sync.Mutex
	addCalled   bool
	addCtxErr   error
	addDeadline bool
}

func newCtxDeduper() *ctxDeduper { return &ctxDeduper{mem: NewMemoryDeduper(8)} }

func (d *ctxDeduper) Has(_ context.Context, key string) (bool, error) {
	if d.hasErr != nil {
		return false, d.hasErr
	}

	return d.mem.Has(key), nil
}

func (d *ctxDeduper) Add(ctx context.Context, key string) error {
	_, hasDeadline := ctx.Deadline()
	d.mu.Lock()
	d.addCalled, d.addCtxErr, d.addDeadline = true, ctx.Err(), hasDeadline
	d.mu.Unlock()
	if d.addErr != nil {
		return d.addErr
	}
	d.mem.Add(key)

	return nil
}

func TestNewWebhookHandler_dedupConflict(t *testing.T) {
	_, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys:         &switchProvider{},
		OnEvent:      nopOnEvent,
		Dedup:        NewMemoryDeduper(8),
		DedupContext: newCtxDeduper(),
	})
	assert.ErrorIs(t, err, ErrDedupConflict)
}

func newCtxDedupHandler(t *testing.T, d ContextDeduper, onEvent func(context.Context, *InvoiceStatusResponse) error,
	log *errLog) (*WebhookHandler, *monobanktest.AcquiringWebhookSigner) {
	t.Helper()
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys:         &switchProvider{key: keyOf(signer)},
		DedupContext: d,
		OnEvent:      onEvent,
		OnError:      log.add,
	})
	require.NoError(t, err)

	return h, signer
}

func TestWebhookHandler_DedupContext(t *testing.T) {
	storeDown := errors.New("store down")

	t.Run("duplicate skipped", func(t *testing.T) {
		var count atomic.Int32
		h, signer := newCtxDedupHandler(t, newCtxDeduper(), func(context.Context, *InvoiceStatusResponse) error {
			count.Add(1)

			return nil
		}, &errLog{})
		body := testBody(t, signer)
		for range 2 {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
			assert.Equal(t, http.StatusOK, w.Code)
		}
		assert.Equal(t, int32(1), count.Load())
	})

	t.Run("Has error fails closed", func(t *testing.T) {
		d := newCtxDeduper()
		d.hasErr = storeDown
		var log errLog
		called := false
		h, signer := newCtxDedupHandler(t, d, func(context.Context, *InvoiceStatusResponse) error {
			called = true

			return nil
		}, &log)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", testBody(t, signer)))
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.False(t, called, "OnEvent must not run when Has fails")
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], storeDown)
	})

	t.Run("Add error still acks", func(t *testing.T) {
		d := newCtxDeduper()
		d.addErr = storeDown
		var log errLog
		h, signer := newCtxDedupHandler(t, d, nopOnEvent, &log)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", testBody(t, signer)))
		assert.Equal(t, http.StatusOK, w.Code)
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], storeDown)
	})

	t.Run("Add survives the request ending", func(t *testing.T) {
		d := newCtxDeduper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// The client hangs up while OnEvent runs.
		h, signer := newCtxDedupHandler(t, d, func(context.Context, *InvoiceStatusResponse) error {
			cancel()

			return nil
		}, &errLog{})
		w := httptest.NewRecorder()
		req := signer.Request(t, http.MethodPost, "/webhook", testBody(t, signer)).WithContext(ctx)
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)

		d.mu.Lock()
		defer d.mu.Unlock()
		require.True(t, d.addCalled)
		assert.NoError(t, d.addCtxErr, "Add must not see the request's cancellation")
		assert.True(t, d.addDeadline, "Add is bounded")
	})
}

// Per-key serialization applies to DedupContext as well.
func TestWebhookHandler_DedupContext_concurrentDuplicateRunsOnce(t *testing.T) {
	d := newDupHarnessWith(t, func() error { return nil }, newCtxDeduper())
	doneA := d.serve(d.request(t))
	<-d.entered
	doneB := d.serve(d.request(t))
	<-d.waiting
	close(d.release)

	assert.Equal(t, http.StatusOK, <-doneA)
	assert.Equal(t, http.StatusOK, <-doneB)
	assert.Equal(t, int32(1), d.count.Load())
}

// A failed Add must not let a waiting or later duplicate run OnEvent
// again in this process.
func TestWebhookHandler_DedupContext_addFailureDoesNotRerun(t *testing.T) {
	cd := newCtxDeduper()
	cd.addErr = errors.New("store down")
	d := newDupHarnessWith(t, func() error { return nil }, cd)
	doneA := d.serve(d.request(t))
	recv(t, d.entered)
	doneB := d.serve(d.request(t))
	recv(t, d.waiting)
	close(d.release)

	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, http.StatusOK, recv(t, d.serve(d.request(t))), "a later delivery")
	assert.Equal(t, int32(1), d.count.Load())
}

// A fetch Warm started goes on until the caller's deadline, when that is
// later than the 45 s every fetch has.
func TestWebhookHandler_WarmUsesCallerDeadline(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	got := make(chan time.Time, 1)
	prov := funcPubKeyProvider(func(ctx context.Context) (*ServerKey, error) {
		d, _ := ctx.Deadline()
		got <- d

		return keyOf(signer), nil
	})
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	want := time.Now().Add(2 * time.Minute)
	ctx, cancel := context.WithDeadline(context.Background(), want)
	defer cancel()
	require.NoError(t, h.Warm(ctx))
	assert.True(t, want.Equal(recv(t, got)))
}
