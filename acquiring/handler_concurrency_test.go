package acquiring

import (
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

// fakeClock is a manually advanced clock for the refresh throttle.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// useFakeClock switches h's refresh throttle to a fake clock that
// starts well past any throttle window opened by the constructor's
// fetch, so the next bad signature may refresh immediately.
func useFakeClock(h *WebhookHandler) *fakeClock {
	c := &fakeClock{now: time.Now().Add(time.Hour)}
	h.keys.Now = c.Now

	return c
}

// funcPubKeyProvider adapts a function to PubKeyProvider.
type funcPubKeyProvider func(ctx context.Context) (*ServerKey, error)

func (f funcPubKeyProvider) PubKey(ctx context.Context) (*ServerKey, error) { return f(ctx) }

func keyOf(s *monobanktest.AcquiringWebhookSigner) *ServerKey {
	return &ServerKey{Key: s.PubKeyField()}
}

func testBody(t *testing.T, s *monobanktest.AcquiringWebhookSigner) []byte {
	t.Helper()

	return s.MarshalBody(t, &InvoiceStatusResponse{
		InvoiceID: "p2_x", Status: InvoiceSuccess, Currency: 980, ModifiedDate: "2099-01-01T00:00:00Z",
	})
}

// recv returns the next value from ch. A regression that leaves a
// request blocked fails the test here instead of hanging until
// go test's -timeout.
func recv[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for a request to finish")

		var zero T

		return zero
	}
}

func serveAsync(h http.Handler, r *http.Request) <-chan int {
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		done <- w.Code
	}()

	return done
}

func nopOnEvent(context.Context, *InvoiceStatusResponse) error { return nil }

// While the key provider keeps failing, refreshes after bad
// signatures must still be throttled: one fetch per interval after a
// failure or a success.
func TestWebhookHandler_failedRefreshIsThrottled(t *testing.T) {
	old := monobanktest.NewAcquiringWebhookSigner(t)
	other := monobanktest.NewAcquiringWebhookSigner(t)
	var calls atomic.Int32
	var fail atomic.Bool
	prov := funcPubKeyProvider(func(context.Context) (*ServerKey, error) {
		calls.Add(1)
		if fail.Load() {
			return nil, errors.New("upstream down")
		}

		return keyOf(old), nil
	})
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	clk := useFakeClock(h)
	fail.Store(true)

	body := testBody(t, other)
	badSig := func() {
		h.ServeHTTP(httptest.NewRecorder(), other.Request(t, http.MethodPost, "/webhook", body))
	}
	for range 20 {
		badSig()
	}
	assert.Equal(t, int32(2), calls.Load(), "one failed refresh, the rest throttled")

	clk.Advance(keycache.FailureBackoff - time.Millisecond)
	badSig()
	assert.Equal(t, int32(2), calls.Load(), "still inside the failure backoff")

	clk.Advance(time.Millisecond)
	fail.Store(false)
	badSig()
	assert.Equal(t, int32(3), calls.Load(), "backoff over, refresh retried")

	clk.Advance(keycache.RefreshInterval - time.Millisecond)
	badSig()
	assert.Equal(t, int32(3), calls.Load(), "inside the success interval")
	clk.Advance(time.Millisecond)
	badSig()
	assert.Equal(t, int32(4), calls.Load())
}

// A provider that never returns must not hold the request past the
// fetch timeout.
func TestWebhookHandler_refreshIsBounded(t *testing.T) {
	old := monobanktest.NewAcquiringWebhookSigner(t)
	other := monobanktest.NewAcquiringWebhookSigner(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	var calls atomic.Int32
	prov := funcPubKeyProvider(func(context.Context) (*ServerKey, error) {
		if calls.Add(1) == 1 {
			return keyOf(old), nil
		}
		<-stop // ignores ctx on purpose

		return nil, errors.New("stopped")
	})
	var errs []error
	var mu sync.Mutex
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys:    prov,
		OnEvent: nopOnEvent,
		OnError: func(err error) { mu.Lock(); errs = append(errs, err); mu.Unlock() },
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	useFakeClock(h)
	h.keys.Wait = 20 * time.Millisecond

	body := testBody(t, other)
	assert.Equal(t, http.StatusServiceUnavailable, recv(t, serveAsync(h, other.Request(t, http.MethodPost, "/webhook", body))))
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, errs, 2)
	assert.ErrorIs(t, errs[0], context.DeadlineExceeded)
	assert.ErrorIs(t, errs[1], ErrBadSignature)
}

// The request that started a key fetch going away must not fail the
// fetch for the requests coalesced onto it.
func TestWebhookHandler_refreshSurvivesInitiatorCancel(t *testing.T) {
	old := monobanktest.NewAcquiringWebhookSigner(t)
	rotated := monobanktest.NewAcquiringWebhookSigner(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	prov := funcPubKeyProvider(func(ctx context.Context) (*ServerKey, error) {
		switch calls.Add(1) {
		case 1:
			return keyOf(old), nil
		case 2:
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return keyOf(rotated), nil
			}
		default:
			return nil, errors.New("unexpected extra fetch")
		}
	})
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	useFakeClock(h)
	waiting := make(chan struct{}, 2)
	h.keys.OnWait = func() { waiting <- struct{}{} }

	body := testBody(t, rotated)
	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := serveAsync(h, rotated.Request(t, http.MethodPost, "/webhook", body).WithContext(ctxA))
	recv(t, started)
	recv(t, waiting)
	doneB := serveAsync(h, rotated.Request(t, http.MethodPost, "/webhook", body))
	recv(t, waiting)

	cancelA()
	assert.Equal(t, http.StatusServiceUnavailable, recv(t, doneA), "A stopped waiting; the cached key alone does not settle it")
	close(release)
	assert.Equal(t, http.StatusOK, recv(t, doneB), "B got the key fetched for A")
	assert.Equal(t, int32(2), calls.Load())
}

// dupHarness runs two deliveries of the same state so that the second
// arrives while the first is inside OnEvent. first decides what the
// first OnEvent call does once released; later calls return nil.
type dupHarness struct {
	h       *WebhookHandler
	body    []byte
	signer  *monobanktest.AcquiringWebhookSigner
	count   atomic.Int32
	entered chan struct{}
	release chan struct{}
	waiting chan struct{}
}

func newDupHarness(t *testing.T, first func() error) *dupHarness {
	t.Helper()

	return newDupHarnessWith(t, first, nil)
}

// newDupHarnessWith is newDupHarness with DedupContext set to cd
// instead of an in-memory Dedup, when cd is non-nil.
func newDupHarnessWith(t *testing.T, first func() error, cd ContextDeduper) *dupHarness {
	t.Helper()
	var legacy Deduper
	if cd == nil {
		legacy = NewMemoryDeduper(8)
	}
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	d := &dupHarness{
		signer:  signer,
		body:    testBody(t, signer),
		entered: make(chan struct{}),
		release: make(chan struct{}),
		waiting: make(chan struct{}, 1),
	}
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys:         funcPubKeyProvider(func(context.Context) (*ServerKey, error) { return keyOf(signer), nil }),
		Dedup:        legacy,
		DedupContext: cd,
		OnEvent: func(context.Context, *InvoiceStatusResponse) error {
			if d.count.Add(1) == 1 {
				close(d.entered)
				<-d.release

				return first()
			}

			return nil
		},
		OnError: func(error) {},
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	h.inflight.OnWait = func(string) { d.waiting <- struct{}{} }
	d.h = h

	return d
}

func (d *dupHarness) request(t *testing.T) *http.Request {
	return d.signer.Request(t, http.MethodPost, "/webhook", d.body)
}

// serve delivers the event and recovers a panic from OnEvent the way
// net/http would, reporting it as status -1.
func (d *dupHarness) serve(r *http.Request) <-chan int {
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		defer func() {
			if recover() != nil {
				done <- -1
			}
		}()
		d.h.ServeHTTP(w, r)
		done <- w.Code
	}()

	return done
}

// Two concurrent deliveries of the same state must run OnEvent once.
func TestWebhookHandler_concurrentDuplicateRunsOnce(t *testing.T) {
	d := newDupHarness(t, func() error { return nil })
	doneA := d.serve(d.request(t))
	recv(t, d.entered)
	doneB := d.serve(d.request(t))
	recv(t, d.waiting) // B is queued behind A, not inside OnEvent
	close(d.release)

	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(1), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len(), "no per-key state left behind")
}

// If the first delivery's OnEvent fails, the waiting duplicate runs it.
func TestWebhookHandler_concurrentDuplicateRetriesAfterFailure(t *testing.T) {
	d := newDupHarness(t, func() error { return errors.New("downstream") })
	doneA := d.serve(d.request(t))
	recv(t, d.entered)
	doneB := d.serve(d.request(t))
	recv(t, d.waiting)
	close(d.release)

	assert.Equal(t, http.StatusInternalServerError, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(2), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len())
}

// A panicking OnEvent must release the key for the waiting duplicate.
func TestWebhookHandler_concurrentDuplicateAfterPanic(t *testing.T) {
	d := newDupHarness(t, func() error { panic("callback bug") })
	doneA := d.serve(d.request(t))
	recv(t, d.entered)
	doneB := d.serve(d.request(t))
	recv(t, d.waiting)
	close(d.release)

	assert.Equal(t, -1, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(2), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len())
}

// A duplicate whose own request ends while it waits gives up with 503.
func TestWebhookHandler_concurrentDuplicateWaitCancelled(t *testing.T) {
	d := newDupHarness(t, func() error { return nil })
	doneA := d.serve(d.request(t))
	recv(t, d.entered)
	ctxB, cancelB := context.WithCancel(context.Background())
	doneB := d.serve(d.request(t).WithContext(ctxB))
	recv(t, d.waiting)
	cancelB()

	assert.Equal(t, http.StatusServiceUnavailable, recv(t, doneB))
	close(d.release)
	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, int32(1), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len())
}
