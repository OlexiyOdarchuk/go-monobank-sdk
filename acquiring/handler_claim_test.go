package acquiring

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// sharedClaims is a ClaimDeduper backed by one map, standing in for a
// store shared by several replicas.
type sharedClaims struct {
	mu        sync.Mutex
	state     map[string]ClaimState // ClaimBusy while held, ClaimDone after Complete
	claimErr  error
	doneErr   error
	releases  int
	ctxErrs   []error // ctx.Err() seen by Complete and Release
	deadlines []bool  // whether their ctx had a deadline
}

func newSharedClaims() *sharedClaims { return &sharedClaims{state: map[string]ClaimState{}} }

func (s *sharedClaims) Claim(_ context.Context, key string) (ClaimState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claimErr != nil {
		return 0, s.claimErr
	}
	if st, ok := s.state[key]; ok {
		return st, nil
	}
	s.state[key] = ClaimBusy

	return ClaimAcquired, nil
}

func (s *sharedClaims) seen(ctx context.Context) {
	_, ok := ctx.Deadline()
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	s.deadlines = append(s.deadlines, ok)
}

func (s *sharedClaims) Complete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen(ctx)
	if s.doneErr != nil {
		return s.doneErr
	}
	s.state[key] = ClaimDone

	return nil
}

func (s *sharedClaims) Release(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen(ctx)
	s.releases++
	delete(s.state, key)

	return nil
}

func newClaimHandler(t *testing.T, signer *monobanktest.AcquiringWebhookSigner, store ClaimDeduper,
	onEvent func(context.Context, *InvoiceStatusResponse) error, log *errLog) *WebhookHandler {
	t.Helper()
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys: &switchProvider{key: keyOf(signer)}, DedupClaim: store, OnEvent: onEvent, OnError: log.add,
	})
	require.NoError(t, err)

	return h
}

func TestNewWebhookHandler_dedupClaimConflict(t *testing.T) {
	for _, opts := range []WebhookHandlerOptions{
		{Dedup: NewMemoryDeduper(8), DedupClaim: newSharedClaims()},
		{DedupContext: newCtxDeduper(), DedupClaim: newSharedClaims()},
	} {
		opts.Keys, opts.OnEvent = &switchProvider{}, nopOnEvent
		_, err := NewWebhookHandler(context.Background(), opts)
		assert.ErrorIs(t, err, ErrDedupConflict)
	}
}

// Two replicas share one claim store: while one runs OnEvent, the
// other answers 503 without running it, and after Complete it acks.
func TestWebhookHandler_DedupClaimAcrossReplicas(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	store := newSharedClaims()
	var count atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	var log errLog
	a := newClaimHandler(t, signer, store, func(context.Context, *InvoiceStatusResponse) error {
		if count.Add(1) == 1 {
			close(entered)
			<-release
		}

		return nil
	}, &log)
	b := newClaimHandler(t, signer, store, func(context.Context, *InvoiceStatusResponse) error {
		count.Add(1)

		return nil
	}, &log)
	body := testBody(t, signer)

	doneA := serveAsync(a, signer.Request(t, http.MethodPost, "/webhook", body))
	recv(t, entered)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "claimed by the other replica")
	close(release)
	assert.Equal(t, http.StatusOK, recv(t, doneA))

	w = httptest.NewRecorder()
	b.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int32(1), count.Load())
	store.mu.Lock()
	defer store.mu.Unlock()
	require.Len(t, store.ctxErrs, 1)
	assert.NoError(t, store.ctxErrs[0])
	assert.True(t, store.deadlines[0], "Complete is bounded")
}

func TestWebhookHandler_DedupClaim(t *testing.T) {
	storeDown := errors.New("store down")

	t.Run("OnEvent error releases the claim", func(t *testing.T) {
		signer := monobanktest.NewAcquiringWebhookSigner(t)
		store := newSharedClaims()
		var count atomic.Int32
		h := newClaimHandler(t, signer, store, func(context.Context, *InvoiceStatusResponse) error {
			if count.Add(1) == 1 {
				return errors.New("db down")
			}

			return nil
		}, &errLog{})
		body := testBody(t, signer)
		for _, want := range []int{http.StatusInternalServerError, http.StatusOK, http.StatusOK} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
			assert.Equal(t, want, w.Code)
		}
		assert.Equal(t, int32(2), count.Load())
		assert.Equal(t, 1, store.releases)
	})

	t.Run("panic releases the claim", func(t *testing.T) {
		signer := monobanktest.NewAcquiringWebhookSigner(t)
		store := newSharedClaims()
		h := newClaimHandler(t, signer, store, func(context.Context, *InvoiceStatusResponse) error {
			panic("boom")
		}, &errLog{})
		func() {
			defer func() { _ = recover() }()
			h.ServeHTTP(httptest.NewRecorder(), signer.Request(t, http.MethodPost, "/webhook", testBody(t, signer)))
		}()
		assert.Equal(t, 1, store.releases)
		assert.Empty(t, store.state)
	})

	t.Run("Claim error fails closed", func(t *testing.T) {
		signer := monobanktest.NewAcquiringWebhookSigner(t)
		store := newSharedClaims()
		store.claimErr = storeDown
		var log errLog
		var count atomic.Int32
		h := newClaimHandler(t, signer, store, func(context.Context, *InvoiceStatusResponse) error {
			count.Add(1)

			return nil
		}, &log)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", testBody(t, signer)))
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Zero(t, count.Load())
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], storeDown)
	})

	t.Run("Complete error acks and is remembered", func(t *testing.T) {
		signer := monobanktest.NewAcquiringWebhookSigner(t)
		store := newSharedClaims()
		store.doneErr = storeDown
		var log errLog
		var count atomic.Int32
		h := newClaimHandler(t, signer, store, func(context.Context, *InvoiceStatusResponse) error {
			count.Add(1)

			return nil
		}, &log)
		body := testBody(t, signer)
		for range 2 {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
			assert.Equal(t, http.StatusOK, w.Code)
		}
		assert.Equal(t, int32(1), count.Load())
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], storeDown)
	})

	t.Run("unknown state fails closed", func(t *testing.T) {
		signer := monobanktest.NewAcquiringWebhookSigner(t)
		store := newSharedClaims()
		var count atomic.Int32
		h := newClaimHandler(t, signer, store, func(context.Context, *InvoiceStatusResponse) error {
			count.Add(1)

			return nil
		}, &errLog{})
		body := testBody(t, signer)
		store.state[deliveryKey("p2_x", body)] = ClaimState(42)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Zero(t, count.Load())
	})
}
