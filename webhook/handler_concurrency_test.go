package webhook

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	secp256k1 "github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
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
// fetch, so the next mismatch may refresh immediately.
func useFakeClock(h *Handler) *fakeClock {
	c := &fakeClock{now: time.Now().Add(time.Hour)}
	h.keys.Now = c.Now

	return c
}

// funcKeyProvider adapts a function to KeyProvider.
type funcKeyProvider func(ctx context.Context) (*bank.ServerKey, error)

func (f funcKeyProvider) ServerKey(ctx context.Context) (*bank.ServerKey, error) { return f(ctx) }

// otherPrivKey is a secp256k1 key unrelated to the real Mono test
// vector, used where a test needs a body it can sign itself or a
// cached key that does NOT verify the real vector.
func otherPrivKey() *ecdsa.PrivateKey {
	seed := [32]byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
		0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10,
		0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18,
		0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x20}

	return secp256k1.PrivKeyFromBytes(seed[:]).ToECDSA()
}

func signWith(t *testing.T, priv *ecdsa.PrivateKey, body string) string {
	t.Helper()
	digest := sha256.Sum256([]byte(body))
	der, err := ecdsa.SignASN1(rand.Reader, priv, digest[:])
	require.NoError(t, err)

	return base64.StdEncoding.EncodeToString(der)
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

func validPOST() *http.Request {
	return signedPOST(testWebhookBody, testWebhookSign, testServerKeyID)
}

// While the key provider keeps failing, refreshes must still be
// throttled: one fetch per interval after a failure or a success.
func TestHandler_failedRefreshIsThrottled(t *testing.T) {
	pub := testServerPubKey(t)
	prov := &fakeKeyProvider{key: &bank.ServerKey{ID: "stale", PubKey: pub}}
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	clk := useFakeClock(h)
	prov.err = errors.New("upstream down")

	mismatch := func() {
		h.ServeHTTP(httptest.NewRecorder(), signedPOST(testWebhookBody, testWebhookSign, "rotated"))
	}
	for range 20 {
		mismatch()
	}
	assert.Equal(t, int32(2), prov.calls.Load(), "one failed refresh, the rest throttled")

	clk.Advance(keycache.FailureBackoff - time.Millisecond)
	mismatch()
	assert.Equal(t, int32(2), prov.calls.Load(), "still inside the failure backoff")

	clk.Advance(time.Millisecond)
	prov.err = nil
	mismatch()
	assert.Equal(t, int32(3), prov.calls.Load(), "backoff over, refresh retried")

	clk.Advance(keycache.RefreshInterval - time.Millisecond)
	mismatch()
	assert.Equal(t, int32(3), prov.calls.Load(), "inside the success interval")
	clk.Advance(time.Millisecond)
	mismatch()
	assert.Equal(t, int32(4), prov.calls.Load())
}

// A provider that never returns must not hold the request past the
// fetch timeout.
func TestHandler_refreshIsBounded(t *testing.T) {
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	var calls atomic.Int32
	prov := funcKeyProvider(func(context.Context) (*bank.ServerKey, error) {
		if calls.Add(1) == 1 {
			return &bank.ServerKey{ID: "stale", PubKey: &otherPrivKey().PublicKey}, nil
		}
		<-stop // ignores ctx on purpose

		return nil, errors.New("stopped")
	})
	var errs []error
	var mu sync.Mutex
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
		OnError: func(err error) { mu.Lock(); errs = append(errs, err); mu.Unlock() },
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	useFakeClock(h)
	h.keys.Timeout = 20 * time.Millisecond

	assert.Equal(t, http.StatusServiceUnavailable, recv(t, serveAsync(h, validPOST())))
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, errs, 2)
	assert.ErrorIs(t, errs[0], context.DeadlineExceeded)
	assert.ErrorIs(t, errs[1], ErrBadSignature)
	assert.Equal(t, "stale", h.KeyID(), "cached key kept")
}

// The request that started a key fetch going away must not fail the
// fetch for the requests coalesced onto it.
func TestHandler_refreshSurvivesInitiatorCancel(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	prov := funcKeyProvider(func(ctx context.Context) (*bank.ServerKey, error) {
		switch calls.Add(1) {
		case 1:
			return &bank.ServerKey{ID: "stale", PubKey: &otherPrivKey().PublicKey}, nil
		case 2:
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return &bank.ServerKey{ID: testServerKeyID, PubKey: testServerPubKey(t)}, nil
			}
		default:
			return nil, errors.New("unexpected extra fetch")
		}
	})
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	useFakeClock(h)
	waiting := make(chan struct{}, 2)
	h.keys.OnWait = func() { waiting <- struct{}{} }

	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := serveAsync(h, validPOST().WithContext(ctxA))
	recv(t, started)
	recv(t, waiting)
	doneB := serveAsync(h, validPOST())
	recv(t, waiting)

	cancelA()
	assert.Equal(t, http.StatusServiceUnavailable, recv(t, doneA), "A stopped waiting; the cached key alone does not settle it")
	close(release)
	assert.Equal(t, http.StatusOK, recv(t, doneB), "B got the key fetched for A")
	assert.Equal(t, int32(2), calls.Load())
	assert.Equal(t, testServerKeyID, h.KeyID())
}

// A provider that panics must not crash the process; the panic is
// reported as a failed fetch.
func TestHandler_refreshProviderPanics(t *testing.T) {
	var calls atomic.Int32
	prov := funcKeyProvider(func(context.Context) (*bank.ServerKey, error) {
		if calls.Add(1) == 1 {
			return &bank.ServerKey{ID: "stale", PubKey: testServerPubKey(t)}, nil
		}
		panic("provider bug")
	})
	var got error
	h, err := NewHandler(context.Background(), Options{
		Keys:    prov,
		OnEvent: func(context.Context, *Response) error { return nil },
		OnError: func(err error) { got = err },
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	useFakeClock(h)

	assert.Equal(t, http.StatusOK, recv(t, serveAsync(h, validPOST())), "cached key still verifies")
	require.Error(t, got)
	assert.Contains(t, got.Error(), "panicked")
}

// recordingDeduper records every Add.
type recordingDeduper struct {
	mu   sync.Mutex
	adds []string
	mem  *MemoryDeduper
}

func (d *recordingDeduper) Has(id string) bool { return d.mem.Has(id) }
func (d *recordingDeduper) Add(id string) {
	d.mu.Lock()
	d.adds = append(d.adds, id)
	d.mu.Unlock()
	d.mem.Add(id)
}

func TestHandler_emptyIDNotAddedToDedup(t *testing.T) {
	priv := otherPrivKey()
	const body = `{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"","time":1,"amount":1,"currencyCode":980}}}`
	dedup := &recordingDeduper{mem: NewMemoryDeduper(8)}
	h, err := NewHandler(context.Background(), Options{
		Keys:    &fakeKeyProvider{key: &bank.ServerKey{ID: "k", PubKey: &priv.PublicKey}},
		Dedup:   dedup,
		OnEvent: func(context.Context, *Response) error { return nil },
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, signedPOST(body, signWith(t, priv, body), "k"))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, []string{unparsedKey([]byte(body))}, dedup.adds, "an empty id must not be recorded")
}

// dupHarness runs two deliveries of the same event so that the second
// arrives while the first is inside OnEvent. first decides what the
// first OnEvent call does once released; later calls return nil.
type dupHarness struct {
	h       *Handler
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
	d := &dupHarness{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		waiting: make(chan struct{}, 1),
	}
	d.h, _ = newTestHandler(t, Options{
		Dedup:        legacy,
		DedupContext: cd,
		OnEvent: func(context.Context, *Response) error {
			if d.count.Add(1) == 1 {
				close(d.entered)
				<-d.release

				return first()
			}

			return nil
		},
		OnError: func(error) {},
	})
	d.h.inflight.OnWait = func(string) { d.waiting <- struct{}{} }

	return d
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

// Two concurrent deliveries of the same event must run OnEvent once.
func TestHandler_concurrentDuplicateRunsOnce(t *testing.T) {
	d := newDupHarness(t, func() error { return nil })
	doneA := d.serve(validPOST())
	recv(t, d.entered)
	doneB := d.serve(validPOST())
	recv(t, d.waiting) // B is queued behind A, not inside OnEvent
	close(d.release)

	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(1), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len(), "no per-id state left behind")
}

// If the first delivery's OnEvent fails, the waiting duplicate runs it.
func TestHandler_concurrentDuplicateRetriesAfterFailure(t *testing.T) {
	d := newDupHarness(t, func() error { return errors.New("downstream") })
	doneA := d.serve(validPOST())
	recv(t, d.entered)
	doneB := d.serve(validPOST())
	recv(t, d.waiting)
	close(d.release)

	assert.Equal(t, http.StatusInternalServerError, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(2), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len())
}

// A panicking OnEvent must release the id for the waiting duplicate.
func TestHandler_concurrentDuplicateAfterPanic(t *testing.T) {
	d := newDupHarness(t, func() error { panic("callback bug") })
	doneA := d.serve(validPOST())
	recv(t, d.entered)
	doneB := d.serve(validPOST())
	recv(t, d.waiting)
	close(d.release)

	assert.Equal(t, -1, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(2), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len())
}

// A duplicate whose own request ends while it waits gives up with 503.
func TestHandler_concurrentDuplicateWaitCancelled(t *testing.T) {
	d := newDupHarness(t, func() error { return nil })
	doneA := d.serve(validPOST())
	recv(t, d.entered)
	ctxB, cancelB := context.WithCancel(context.Background())
	doneB := d.serve(validPOST().WithContext(ctxB))
	recv(t, d.waiting)
	cancelB()

	assert.Equal(t, http.StatusServiceUnavailable, recv(t, doneB))
	close(d.release)
	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, int32(1), d.count.Load())
	assert.Equal(t, 0, d.h.inflight.Len())
}
