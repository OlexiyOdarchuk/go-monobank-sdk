package acquiring_test

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// receiptServer answers 502 once, then 200, and counts the requests.
func receiptServer(t *testing.T, opts ...monobank.Option) (*acquiring.Client, *atomic.Int32) {
	t.Helper()

	return flakyServer(t, http.MethodGet, "/api/merchant/invoice/receipt", `{"file":"cGRm"}`, opts...)
}

// flakyServer answers 502 to the first request to method and path,
// then 200 with body, and counts the requests.
func flakyServer(t *testing.T, method, path, body string, opts ...monobank.Option) (*acquiring.Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := monobanktest.NewServer(t)
	seq := monobanktest.Sequence(
		monobanktest.Status(http.StatusBadGateway),
		monobanktest.JSON(body),
	)
	srv.Handle(method, path,
		monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			seq.RespondHTTP(w, r)
		}))
	opts = append([]monobank.Option{srv.Option(),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond)}, opts...)
	cli := acquiring.New("tok", opts...)

	return cli, &n
}

// sendOnce lists every acquiring endpoint whose method the root client
// would retry but which is not safe to repeat, so it is sent once. Add
// an endpoint here when marking it.
var sendOnce = []struct {
	name, method, path, body string
	call                     func(*acquiring.Client) error
}{
	// The email variant makes the bank send a letter, so a retry after
	// a 502 the bank had already acted on would send the customer a
	// second one.
	{"Receipt with email", http.MethodGet, "/api/merchant/invoice/receipt", `{"file":"cGRm"}`, func(c *acquiring.Client) error {
		_, err := c.Receipt(context.Background(), "inv-1", "buyer@example.com")

		return err
	}},
	// A 502 can arrive after the bank has removed the card, and a retry
	// would then report a deletion that worked as a failure.
	{"DeleteCard of a wallet card", http.MethodDelete, "/api/merchant/wallet/card", `{}`, func(c *acquiring.Client) error {
		return c.DeleteCard(context.Background(), "tok-1")
	}},
}

// Each marked endpoint reaches the server once after a 502, also with
// WithUnsafeRetries, which covers only POST and PATCH.
func TestSendOnceEndpoints(t *testing.T) {
	for _, tc := range sendOnce {
		for _, unsafe := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/unsafe=%t", tc.name, unsafe), func(t *testing.T) {
				cli, n := flakyServer(t, tc.method, tc.path, tc.body, monobank.WithUnsafeRetries(unsafe))

				err := tc.call(cli)
				var apiErr *monobank.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.Equal(t, int32(1), n.Load())
			})
		}
	}
}

func TestReceipt_withoutEmailIsRetried(t *testing.T) {
	cli, n := receiptServer(t)

	out, err := cli.Receipt(context.Background(), "inv-1", "")
	require.NoError(t, err)
	assert.Equal(t, "cGRm", out.File)
	assert.Equal(t, int32(2), n.Load())
}
