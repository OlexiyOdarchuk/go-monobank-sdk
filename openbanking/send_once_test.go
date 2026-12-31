package openbanking

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The calls that create or start something are sent once, also with
// WithUnsafeRetries.
func TestCreatesAreSentOnce(t *testing.T) {
	for _, tc := range createCalls {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n.Add(1)
				w.WriteHeader(http.StatusBadGateway)
			}))
			defer srv.Close()
			cli := New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(true))
			defer func() { _ = cli.Close() }()

			_, _, err := tc.call(t.Context(), cli)
			assertStatusError(t, err, http.StatusBadGateway)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}
