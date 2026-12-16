package acquiring_test

import (
	"context"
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
func receiptServer(t *testing.T) (*acquiring.Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := monobanktest.NewServer(t)
	seq := monobanktest.Sequence(
		monobanktest.Status(http.StatusBadGateway),
		monobanktest.JSON(`{"file":"cGRm"}`),
	)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/receipt",
		monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			seq.RespondHTTP(w, r)
		}))
	cli := acquiring.New("tok", srv.Option(),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond))

	return cli, &n
}

// The email variant makes the bank send a letter, so a retry after a
// 502 the bank had already acted on would send the customer a second
// one.
func TestReceipt_withEmailIsNotRetried(t *testing.T) {
	cli, n := receiptServer(t)

	_, err := cli.Receipt(context.Background(), "inv-1", "buyer@example.com")
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, int32(1), n.Load())
}

func TestReceipt_withoutEmailIsRetried(t *testing.T) {
	cli, n := receiptServer(t)

	out, err := cli.Receipt(context.Background(), "inv-1", "")
	require.NoError(t, err)
	assert.Equal(t, "cGRm", out.File)
	assert.Equal(t, int32(2), n.Load())
}
