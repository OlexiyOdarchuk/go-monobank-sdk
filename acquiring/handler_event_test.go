package acquiring

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

type ctxKey struct{}

// errOrNil lets atomic.Value hold a nil error.
type errOrNil struct{ err error }

// OnEvent must finish and be recorded when the request ends while it
// runs, with every kind of deduper, and keep the request's values.
func TestWebhookHandler_OnEventOutlivesRequest(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	body := testBody(t, signer)
	key := deliveryKey("p2_x", body)
	legacy := NewMemoryDeduper(8)
	withCtx := newCtxDeduper()
	claims := newSharedClaims()
	cases := []struct {
		name     string
		opts     WebhookHandlerOptions
		recorded func() bool
	}{
		{"no deduper", WebhookHandlerOptions{}, nil},
		{"Dedup", WebhookHandlerOptions{Dedup: legacy}, func() bool { return legacy.Has(key) }},
		{"DedupContext", WebhookHandlerOptions{DedupContext: withCtx}, func() bool { return withCtx.mem.Has(key) }},
		{"DedupClaim", WebhookHandlerOptions{DedupClaim: claims}, func() bool {
			claims.mu.Lock()
			defer claims.mu.Unlock()

			return claims.state[key] == ClaimDone
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var ctxErr atomic.Value
			opts := tc.opts
			opts.Keys = &switchProvider{key: keyOf(signer)}
			opts.OnEvent = func(ctx context.Context, _ *InvoiceStatusResponse) error {
				close(entered)
				<-release
				ctxErr.Store(errOrNil{ctx.Err()})
				assert.Equal(t, "v", ctx.Value(ctxKey{}))
				_, ok := ctx.Deadline()
				assert.True(t, ok, "bounded by EventTimeout")

				return nil
			}
			h, err := NewWebhookHandler(context.Background(), opts)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "v"))
			done := serveAsync(h, signer.Request(t, http.MethodPost, "/webhook", body).WithContext(ctx))
			recv(t, entered)
			cancel()
			close(release)

			assert.Equal(t, http.StatusOK, recv(t, done))
			assert.Equal(t, errOrNil{}, ctxErr.Load())
			if tc.recorded != nil {
				assert.True(t, tc.recorded(), "recorded by the deduper")
			}
		})
	}
}

// The first delivery's request ending must not let a waiting duplicate
// in before its OnEvent has finished.
func TestWebhookHandler_duplicateWaitsForDetachedOnEvent(t *testing.T) {
	d := newDupHarness(t, func() error { return nil })
	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := serveAsync(d.h, d.request(t).WithContext(ctxA))
	recv(t, d.entered)
	doneB := serveAsync(d.h, d.request(t))
	recv(t, d.waiting)
	cancelA()
	select {
	case code := <-doneB:
		t.Fatalf("duplicate answered %d while the first OnEvent ran", code)
	case <-time.After(50 * time.Millisecond):
	}
	close(d.release)

	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(1), d.count.Load())
}

func TestWebhookHandler_EventTimeout(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	body := testBody(t, signer)

	t.Run("ends OnEvent's context and releases the claim", func(t *testing.T) {
		store := newSharedClaims()
		var log errLog
		h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
			Keys:         &switchProvider{key: keyOf(signer)},
			DedupClaim:   store,
			EventTimeout: 20 * time.Millisecond,
			OnError:      log.add,
			OnEvent: func(ctx context.Context, _ *InvoiceStatusResponse) error {
				<-ctx.Done()

				return ctx.Err()
			},
		})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], context.DeadlineExceeded)
		assert.Equal(t, 1, store.releases)
		assert.Equal(t, []error{nil}, store.ctxErrs, "Release gets its own bound")
		assert.Empty(t, store.state)
	})
	t.Run("defaults to 30 s", func(t *testing.T) {
		var left time.Duration
		h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
			Keys: &switchProvider{key: keyOf(signer)},
			OnEvent: func(ctx context.Context, _ *InvoiceStatusResponse) error {
				dl, _ := ctx.Deadline()
				left = time.Until(dl)

				return nil
			},
		})
		require.NoError(t, err)
		h.ServeHTTP(httptest.NewRecorder(), signer.Request(t, http.MethodPost, "/webhook", body))
		assert.InDelta(t, defaultEventTimeout.Seconds(), left.Seconds(), 1)
	})
}
