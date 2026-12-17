package corporate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// A 502 can arrive after the bank has canceled the request, so
// SignatureCancel is sent once, also with WithUnsafeRetries, which
// covers only POST and PATCH.
func TestSignatureCancel_sentOnce(t *testing.T) {
	for _, unsafe := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsafe=%t", unsafe), func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodDelete, r.Method)
				if n.Add(1) == 1 {
					w.WriteHeader(http.StatusBadGateway)
				}
			}))
			t.Cleanup(srv.Close)
			c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
			require.NoError(t, err)

			err = c.SignatureCancel(context.Background(), "r-9")
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}
