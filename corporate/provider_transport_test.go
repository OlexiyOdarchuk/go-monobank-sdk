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

// RenameCancel is a marked POST with no body and no key. The transport
// follows the client's rule: whatever the first attempt ends with, net/http
// does not send the request again, with or without WithUnsafeRetries, and
// the request keeps the framing net/http writes for a POST with no body.
func TestRenameCancel_transportFollowsRetryRules(t *testing.T) {
	for faultName, fault := range h2test.Faults {
		for _, unsafe := range []bool{false, true} {
			t.Run(faultName+fmt.Sprintf("/unsafe=%t", unsafe), func(t *testing.T) {
				t.Parallel()
				srv := h2test.New(t, fault)
				c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client(t)),
					monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
				require.NoError(t, err)

				out, err := c.RenameCancel(context.Background())

				require.Error(t, err)
				require.NotErrorIs(t, err, context.Canceled, "the caller canceled nothing")
				assert.Nil(t, out)
				assert.Equal(t, []h2test.Request{{EndsWithHeaders: true, ZeroLength: true}}, srv.Requests())
			})
		}
	}
}

// SignatureCancel is a marked DELETE; the same rule holds for it.
func TestSignatureCancel_transportFollowsRetryRules(t *testing.T) {
	for faultName, fault := range h2test.Faults {
		for _, unsafe := range []bool{false, true} {
			t.Run(faultName+fmt.Sprintf("/unsafe=%t", unsafe), func(t *testing.T) {
				t.Parallel()
				srv := h2test.New(t, fault)
				c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client(t)),
					monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithUnsafeRetries(unsafe))
				require.NoError(t, err)

				err = c.SignatureCancel(context.Background(), "r-9")

				require.Error(t, err)
				assert.Equal(t, []string{""}, srv.Bodies())
			})
		}
	}
}
