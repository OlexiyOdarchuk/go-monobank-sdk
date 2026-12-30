package acquiring

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// neverSeen is a Deduper that remembers nothing.
type neverSeen struct{}

func (neverSeen) Has(string) bool { return false }
func (neverSeen) Add(string)      {}

// countRuns returns options whose OnEvent counts its runs in runs.
func countRuns(runs *atomic.Int32) WebhookHandlerOptions {
	return WebhookHandlerOptions{OnEvent: func(context.Context, *InvoiceStatusResponse) error { runs.Add(1); return nil }}
}

// newDedupTestHandler returns a handler with opts and a function that
// delivers one signed event to it, the same one each time.
func newDedupTestHandler(t *testing.T, opts WebhookHandlerOptions) (*WebhookHandler, func(http.Handler) int) {
	t.Helper()
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	body := testBody(t, signer)
	opts.Keys = &switchProvider{key: keyOf(signer)}
	h, err := NewWebhookHandler(context.Background(), opts)
	require.NoError(t, err)

	return h, func(h http.Handler) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))

		return w.Code
	}
}

// Without a deduper of the caller, the handler uses one of its own.
func TestWebhookHandler_deduplicatesByDefault(t *testing.T) {
	var runs atomic.Int32
	h, post := newDedupTestHandler(t, countRuns(&runs))
	for range 2 {
		assert.Equal(t, http.StatusOK, post(h))
	}
	assert.Equal(t, int32(1), runs.Load())

	other, postOther := newDedupTestHandler(t, countRuns(&runs))
	assert.Equal(t, http.StatusOK, postOther(other))
	assert.Equal(t, int32(2), runs.Load(), "each handler has its own memory")
}

// The default deduper records an event only after OnEvent succeeded.
func TestWebhookHandler_defaultDeduperDoesNotRecordAFailure(t *testing.T) {
	var runs atomic.Int32
	h, post := newDedupTestHandler(t, WebhookHandlerOptions{OnEvent: func(context.Context, *InvoiceStatusResponse) error {
		if runs.Add(1) == 1 {
			return errors.New("failed on purpose")
		}

		return nil
	}})
	for _, want := range []int{http.StatusInternalServerError, http.StatusOK, http.StatusOK} {
		assert.Equal(t, want, post(h))
	}
	assert.Equal(t, int32(2), runs.Load())
}

// The default deduper keeps 100 000 events and forgets the oldest first.
func TestWebhookHandler_defaultDeduperCapacity(t *testing.T) {
	for _, tc := range []struct{ others, runs int }{{99_999, 1}, {100_000, 2}} {
		t.Run(strconv.Itoa(tc.others)+" other events", func(t *testing.T) {
			var runs atomic.Int32
			h, post := newDedupTestHandler(t, countRuns(&runs))
			require.Equal(t, http.StatusOK, post(h))
			require.NotNil(t, h.dedup)
			for i := range tc.others {
				require.NoError(t, h.dedup.Complete(context.Background(), "other"+strconv.Itoa(i), ""))
			}
			assert.Equal(t, http.StatusOK, post(h))
			assert.Equal(t, int32(tc.runs), runs.Load())
		})
	}
}

func TestWebhookHandler_callersDeduperWins(t *testing.T) {
	for name, set := range map[string]func(*WebhookHandlerOptions){
		"Dedup":        func(o *WebhookHandlerOptions) { o.Dedup = neverSeen{} },
		"DedupContext": func(o *WebhookHandlerOptions) { o.DedupContext = legacyDeduper{neverSeen{}} },
		"DedupClaim":   func(o *WebhookHandlerOptions) { o.DedupClaim = alwaysAcquired{} },
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			opts := countRuns(&runs)
			set(&opts)
			h, post := newDedupTestHandler(t, opts)
			for range 2 {
				assert.Equal(t, http.StatusOK, post(h))
			}
			assert.Equal(t, int32(2), runs.Load(), "only the caller's deduper is asked")
		})
	}
}

func TestWebhookHandler_NoDedup(t *testing.T) {
	var runs atomic.Int32
	opts := countRuns(&runs)
	opts.NoDedup = true
	h, post := newDedupTestHandler(t, opts)
	for range 2 {
		assert.Equal(t, http.StatusOK, post(h))
	}
	assert.Equal(t, int32(2), runs.Load())
}

func TestNewWebhookHandler_NoDedupConflictsWithADeduper(t *testing.T) {
	for name, set := range map[string]func(*WebhookHandlerOptions){
		"Dedup":        func(o *WebhookHandlerOptions) { o.Dedup = neverSeen{} },
		"DedupContext": func(o *WebhookHandlerOptions) { o.DedupContext = newCtxDeduper() },
		"DedupClaim":   func(o *WebhookHandlerOptions) { o.DedupClaim = newSharedClaims() },
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			opts := countRuns(&runs)
			opts.Keys, opts.NoDedup = &switchProvider{}, true
			set(&opts)
			_, err := NewWebhookHandler(context.Background(), opts)
			assert.ErrorIs(t, err, ErrDedupConflict)
		})
	}
}

// The default capacity is 100 000, for a capacity ≤ 0 and the zero value.
func TestMemoryDeduper_defaultCapacity(t *testing.T) {
	for name, d := range map[string]*MemoryDeduper{
		"zero value": {}, "zero": NewMemoryDeduper(0), "negative": NewMemoryDeduper(-1),
	} {
		t.Run(name, func(t *testing.T) {
			for i := range 100_000 {
				d.Add("k" + strconv.Itoa(i))
			}
			assert.Equal(t, 100_000, d.Len())
			d.Add("one more")
			assert.Equal(t, 100_000, d.Len())
			assert.False(t, d.Has("k0"), "the oldest key was evicted")
			assert.True(t, d.Has("k1"))
			assert.True(t, d.Has("one more"))
		})
	}
}

type alwaysAcquired struct{}

func (alwaysAcquired) Claim(context.Context, string) (ClaimState, error) { return ClaimAcquired, nil }
func (alwaysAcquired) Complete(context.Context, string) error            { return nil }
func (alwaysAcquired) Release(context.Context, string) error             { return nil }
