package corporate

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/h2test"
)

// RegistrationCancel is a marked POST with a body and no key. The
// transport follows the client's rule: whatever the first attempt ends
// with, net/http does not send the request again, with or without
// WithUnsafeRetries.
func TestRegistrationCancel_transportFollowsRetryRules(t *testing.T) {
	for faultName, fault := range h2test.Faults {
		for _, unsafe := range []bool{false, true} {
			t.Run(faultName+fmt.Sprintf("/unsafe=%t", unsafe), func(t *testing.T) {
				t.Parallel()
				srv := h2test.New(t, fault)
				c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client(t)),
					monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
				require.NoError(t, err)

				out, err := c.RegistrationCancel(context.Background(), []byte("PEM"))

				require.Error(t, err)
				assert.Nil(t, out)
				assert.Equal(t, []h2test.Request{{Body: `{"pubkey":"UEVN"}`}}, srv.Requests())
			})
		}
	}
}

// The same for the calls that create something.
func TestCreates_transportFollowsRetryRules(t *testing.T) {
	for name, call := range createCalls() {
		for faultName, fault := range h2test.Faults {
			t.Run(name+"/"+faultName, func(t *testing.T) {
				t.Parallel()
				srv := h2test.New(t, fault)
				c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client(t)),
					monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(true))
				require.NoError(t, err)

				require.Error(t, call(c))
				assert.Len(t, srv.Requests(), 1)
			})
		}
	}
}
