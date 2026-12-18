package webhook

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A MemoryDeduper declared without NewMemoryDeduper records keys: Add
// after OnEvent must not panic, or the delivery would run OnEvent again on
// every redelivery.
func TestHandler_zeroMemoryDeduperRecords(t *testing.T) {
	for name, set := range map[string]func(*Options){
		"Dedup":        func(o *Options) { o.Dedup = &MemoryDeduper{} },
		"DedupContext": func(o *Options) { o.DedupContext = memoryContextDeduper{&MemoryDeduper{}} },
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			opts := Options{OnEvent: func(context.Context, *Response) error { runs.Add(1); return nil }}
			set(&opts)
			h, _ := newTestHandler(t, opts)

			for range 3 {
				code := -1
				func() {
					// A panic here would end the whole test binary, not only this test.
					defer func() {
						if p := recover(); p != nil {
							t.Errorf("the handler panicked: %v", p)
						}
					}()
					code = serve(h, validPOST())
				}()
				assert.Equal(t, http.StatusOK, code)
			}
			assert.Equal(t, int32(1), runs.Load())
		})
	}
}

func TestMemoryDeduper_zeroValue(t *testing.T) {
	var d MemoryDeduper
	assert.Equal(t, 0, d.Len())
	assert.False(t, d.Has("a"))
	d.Add("")
	assert.Equal(t, 0, d.Len(), "an empty key is ignored")

	for i := range defaultMemoryCapacity + 1 {
		d.Add("k" + strconv.Itoa(i))
	}
	assert.Equal(t, defaultMemoryCapacity, d.Len(), "the default capacity")
	assert.False(t, d.Has("k0"), "the oldest key was evicted")
	assert.True(t, d.Has("k"+strconv.Itoa(defaultMemoryCapacity)))
}

// A panic in OnEvent comes out of ServeHTTP unchanged, as the server's own
// recovery expects, and the key is released: it is not left held, the
// redelivery runs OnEvent again, and the delivery after it is recorded.
func TestHandler_panicInOnEventReleasesTheKey(t *testing.T) {
	for name, set := range map[string]func(*Options, *sharedClaims){
		"Dedup":        func(o *Options, _ *sharedClaims) { o.Dedup = NewMemoryDeduper(8) },
		"DedupContext": func(o *Options, _ *sharedClaims) { o.DedupContext = memoryContextDeduper{NewMemoryDeduper(8)} },
		"DedupClaim":   func(o *Options, s *sharedClaims) { o.DedupClaim = s },
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			store := newSharedClaims()
			opts := Options{OnEvent: func(context.Context, *Response) error {
				if runs.Add(1) == 1 {
					panic("boom")
				}

				return nil
			}}
			set(&opts, store)
			h, _ := newTestHandler(t, opts)

			assert.Panics(t, func() { serve(h, validPOST()) })
			assert.Equal(t, 0, h.inflight.Len(), "the key is not left held")
			assert.Equal(t, http.StatusOK, serve(h, validPOST()), "the redelivery runs OnEvent")
			assert.Equal(t, http.StatusOK, serve(h, validPOST()), "and is recorded after it succeeded")
			assert.Equal(t, int32(2), runs.Load())
			if name == "DedupClaim" {
				require.Equal(t, 1, store.releases)
			}
		})
	}
}
