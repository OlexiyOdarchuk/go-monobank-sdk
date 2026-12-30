package webhook

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// neverSeen is a Deduper that remembers nothing.
type neverSeen struct{}

func (neverSeen) Has(string) bool { return false }
func (neverSeen) Add(string)      {}

// countRuns returns options whose OnEvent counts its runs in runs.
func countRuns(runs *atomic.Int32) Options {
	return Options{OnEvent: func(context.Context, *Response) error { runs.Add(1); return nil }}
}

// Without a deduper of the caller, the handler uses one of its own.
func TestHandler_deduplicatesByDefault(t *testing.T) {
	var runs atomic.Int32
	h, _ := newTestHandler(t, countRuns(&runs))
	for range 2 {
		assert.Equal(t, http.StatusOK, serve(h, validPOST()))
	}
	assert.Equal(t, int32(1), runs.Load())

	other, _ := newTestHandler(t, countRuns(&runs))
	assert.Equal(t, http.StatusOK, serve(other, validPOST()))
	assert.Equal(t, int32(2), runs.Load(), "each handler has its own memory")
}

// The default deduper records an event only after OnEvent succeeded.
func TestHandler_defaultDeduperDoesNotRecordAFailure(t *testing.T) {
	var runs atomic.Int32
	h, _ := newTestHandler(t, Options{OnEvent: func(context.Context, *Response) error {
		if runs.Add(1) == 1 {
			return errors.New("failed on purpose")
		}

		return nil
	}})
	for _, want := range []int{http.StatusInternalServerError, http.StatusOK, http.StatusOK} {
		assert.Equal(t, want, serve(h, validPOST()))
	}
	assert.Equal(t, int32(2), runs.Load())
}

// The default deduper keeps 100 000 events and forgets the oldest first.
func TestHandler_defaultDeduperCapacity(t *testing.T) {
	for _, tc := range []struct{ others, runs int }{{99_999, 1}, {100_000, 2}} {
		t.Run(strconv.Itoa(tc.others)+" other events", func(t *testing.T) {
			var runs atomic.Int32
			h, _ := newTestHandler(t, countRuns(&runs))
			require.Equal(t, http.StatusOK, serve(h, validPOST()))
			require.NotNil(t, h.dedup)
			for i := range tc.others {
				require.NoError(t, h.dedup.Complete(context.Background(), "other"+strconv.Itoa(i), ""))
			}
			assert.Equal(t, http.StatusOK, serve(h, validPOST()))
			assert.Equal(t, int32(tc.runs), runs.Load())
		})
	}
}

func TestHandler_callersDeduperWins(t *testing.T) {
	for name, set := range map[string]func(*Options){
		"Dedup":        func(o *Options) { o.Dedup = neverSeen{} },
		"DedupContext": func(o *Options) { o.DedupContext = legacyDeduper{neverSeen{}} },
		"DedupClaim":   func(o *Options) { o.DedupClaim = alwaysAcquired{} },
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			opts := countRuns(&runs)
			set(&opts)
			h, _ := newTestHandler(t, opts)
			for range 2 {
				assert.Equal(t, http.StatusOK, serve(h, validPOST()))
			}
			assert.Equal(t, int32(2), runs.Load(), "only the caller's deduper is asked")
		})
	}
}

func TestHandler_NoDedup(t *testing.T) {
	var runs atomic.Int32
	opts := countRuns(&runs)
	opts.NoDedup = true
	h, _ := newTestHandler(t, opts)
	for range 2 {
		assert.Equal(t, http.StatusOK, serve(h, validPOST()))
	}
	assert.Equal(t, int32(2), runs.Load())
}

func TestNewHandler_NoDedupConflictsWithADeduper(t *testing.T) {
	for name, set := range map[string]func(*Options){
		"Dedup":        func(o *Options) { o.Dedup = neverSeen{} },
		"DedupContext": func(o *Options) { o.DedupContext = newCtxDeduper() },
		"DedupClaim":   func(o *Options) { o.DedupClaim = newSharedClaims() },
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			opts := countRuns(&runs)
			opts.Keys, opts.NoDedup = &fakeKeyProvider{}, true
			set(&opts)
			_, err := NewHandler(context.Background(), opts)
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
