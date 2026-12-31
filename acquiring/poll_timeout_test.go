package acquiring_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// hang answers only when the request is abandoned, like a bank that
// stopped responding.
var hang = monobanktest.ResponderFunc(func(_ http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
})

func TestPollInvoice_timeoutDuringRequestKeepsLastStatus(t *testing.T) {
	t.Parallel()
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/status", monobanktest.Sequence(
		monobanktest.JSON(`{"invoiceId":"p2_x","status":"processing","amount":4200,"ccy":980}`),
		hang,
	))
	cli := acquiring.New("tok", srv.Option())

	inv, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{
		Interval: 10 * time.Millisecond,
		Timeout:  700 * time.Millisecond,
	})
	require.ErrorIs(t, err, acquiring.ErrPollTimeout)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotNil(t, inv)
	assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
}

func TestPollInvoice_timeoutDuringFirstRequest(t *testing.T) {
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/status", hang)
	cli := acquiring.New("tok", srv.Option())

	inv, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{
		Timeout: 100 * time.Millisecond,
	})
	require.ErrorIs(t, err, acquiring.ErrPollTimeout)
	assert.Nil(t, inv)
}

func TestPollInvoice_callerDeadlineDuringRequest(t *testing.T) {
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/status", hang)
	cli := acquiring.New("tok", srv.Option())

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := cli.PollInvoice(ctx, "p2_x", acquiring.PollOptions{})
	require.ErrorIs(t, err, acquiring.ErrPollTimeout)
}

func TestPollInvoice_cancelDuringRequestIsNotTimeout(t *testing.T) {
	t.Parallel()
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/status", monobanktest.Sequence(
		monobanktest.JSON(`{"invoiceId":"p2_x","status":"processing","amount":4200,"ccy":980}`),
		hang,
	))
	cli := acquiring.New("tok", srv.Option())

	ctx, cancel := context.WithCancel(context.Background())
	// The second poll starts after the 500 ms minimum interval and hangs.
	time.AfterFunc(800*time.Millisecond, cancel)
	inv, err := cli.PollInvoice(ctx, "p2_x", acquiring.PollOptions{
		Interval: 10 * time.Millisecond,
		Timeout:  5 * time.Second,
	})
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
	require.NotNil(t, inv)
	assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
}
