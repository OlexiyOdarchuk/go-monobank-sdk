package acquiring

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// A MemoryDeduper declared without NewMemoryDeduper records keys: Add
// after OnEvent must not panic, or the delivery would run OnEvent again on
// every redelivery.
func TestWebhookHandler_zeroMemoryDeduperRecords(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	body := testBody(t, signer)
	for name, set := range map[string]func(*WebhookHandlerOptions){
		"Dedup": func(o *WebhookHandlerOptions) { o.Dedup = &MemoryDeduper{} },
		"DedupContext": func(o *WebhookHandlerOptions) {
			o.DedupContext = &ctxDeduper{mem: &MemoryDeduper{}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			opts := WebhookHandlerOptions{
				Keys:    &switchProvider{key: keyOf(signer)},
				OnEvent: func(context.Context, *InvoiceStatusResponse) error { runs.Add(1); return nil },
			}
			set(&opts)
			h, err := NewWebhookHandler(context.Background(), opts)
			require.NoError(t, err)

			for range 3 {
				code := -1
				func() {
					// A panic here would end the whole test binary, not only this test.
					defer func() {
						if p := recover(); p != nil {
							t.Errorf("the handler panicked: %v", p)
						}
					}()
					w := httptest.NewRecorder()
					h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
					code = w.Code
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
func TestWebhookHandler_panicInOnEventReleasesTheKey(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	body := testBody(t, signer)
	for name, set := range map[string]func(*WebhookHandlerOptions, *sharedClaims){
		"Dedup": func(o *WebhookHandlerOptions, _ *sharedClaims) { o.Dedup = NewMemoryDeduper(8) },
		"DedupContext": func(o *WebhookHandlerOptions, _ *sharedClaims) {
			o.DedupContext = newCtxDeduper()
		},
		"DedupClaim": func(o *WebhookHandlerOptions, s *sharedClaims) { o.DedupClaim = s },
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			store := newSharedClaims()
			opts := WebhookHandlerOptions{
				Keys: &switchProvider{key: keyOf(signer)},
				OnEvent: func(context.Context, *InvoiceStatusResponse) error {
					if runs.Add(1) == 1 {
						panic("boom")
					}

					return nil
				},
			}
			set(&opts, store)
			h, err := NewWebhookHandler(context.Background(), opts)
			require.NoError(t, err)
			post := func() int {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))

				return w.Code
			}

			assert.Panics(t, func() { post() })
			assert.Equal(t, 0, h.inflight.Len(), "the key is not left held")
			assert.Equal(t, http.StatusOK, post(), "the redelivery runs OnEvent")
			assert.Equal(t, http.StatusOK, post(), "and is recorded after it succeeded")
			assert.Equal(t, int32(2), runs.Load())
			if name == "DedupClaim" {
				require.Equal(t, 1, store.releases)
			}
		})
	}
}
