package webhook

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// The bank makes three attempts, the second about 60 s after the first, and
// then switches the webhook off. One key request that never ends costs the
// first of them only, whether it was for the first key or for a changed one.
func TestHandler_oneHungKeyRequestCostsOneDelivery(t *testing.T) {
	for name, rotated := range map[string]bool{"no key yet": false, "changed key": true} {
		for _, repeat := range []time.Duration{58, 60, 61, 63, 64, 66} {
			synctest.Test(t, func(t *testing.T) {
				hang, calls := 1, 0
				if rotated {
					hang = 2
				}
				other, err := secp256k1.GeneratePrivateKey()
				require.NoError(t, err)
				old := &bank.ServerKey{ID: "old", PubKey: other.PubKey().ToECDSA()}
				key := realKey(t)
				events := 0
				h, err := NewHandler(t.Context(), Options{
					Keys: funcKeyProvider(func(ctx context.Context) (*bank.ServerKey, error) {
						calls++
						switch {
						case calls == hang:
							<-ctx.Done()

							return nil, ctx.Err()
						case rotated && calls == 1:
							return old, nil
						default:
							return key, nil
						}
					}),
					OnEvent: func(context.Context, *Response) error { events++; return nil },
				})
				require.NoError(t, err)
				if rotated {
					require.NoError(t, h.Warm(t.Context()))
					time.Sleep(time.Hour)
				}

				start := time.Now()
				assert.Equal(t, http.StatusServiceUnavailable, serve(h, validPOST()))
				assert.Less(t, time.Since(start), 5*time.Second)
				time.Sleep(repeat*time.Second - time.Since(start))
				assert.Equal(t, http.StatusOK, serve(h, validPOST()), "%s, the repeat after %d s", name, repeat)
				assert.Equal(t, 1, events)
				time.Sleep(time.Minute)
			})
		}
	}
}
