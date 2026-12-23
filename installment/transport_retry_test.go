package installment

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/h2test"
)

// The API documents no idempotency key and the client has no retries,
// so the transport must not repeat a request either. The two calls
// cover the two functions that send requests.
func TestClient_transportFollowsRetryRules(t *testing.T) {
	calls := map[string]func(context.Context, *Client) error{
		"JSON answer": func(ctx context.Context, c *Client) error {
			_, err := c.OrderState(ctx, "o1")

			return err
		},
		"PDF answer": func(ctx context.Context, c *Client) error {
			_, err := c.GuaranteeLetterPDF(ctx, &OrderDataRequest{OrderID: "o1"})

			return err
		},
	}
	for faultName, fault := range h2test.Faults {
		for callName, call := range calls {
			t.Run(faultName+"/"+callName, func(t *testing.T) {
				t.Parallel()
				srv := h2test.New(t, fault)
				c, err := New("store", "secret", WithBaseURL(srv.URL), WithHTTPClient(srv.Client(t)))
				require.NoError(t, err)

				require.Error(t, call(context.Background(), c))
				assert.Len(t, srv.Bodies(), 1)
			})
		}
	}
}
