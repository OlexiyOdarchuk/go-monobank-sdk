package acquiring_test

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// failIfSent registers path on a fake server that fails the test when
// a request reaches it.
func failIfSent(t *testing.T, path string) *acquiring.Client {
	t.Helper()
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodPost, path,
		monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			t.Errorf("request sent: %s", body)
			_, _ = w.Write([]byte(`{"status":"success"}`))
		}))

	return acquiring.New("tok", srv.Option())
}

func TestCancelInvoice_negativeAmountNotSent(t *testing.T) {
	cli := failIfSent(t, "/api/merchant/invoice/cancel")

	out, err := cli.CancelInvoice(context.Background(),
		&acquiring.CancelRequest{InvoiceID: "inv-1", Amount: -100})
	require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
	assert.Nil(t, out)
}

func TestFinalizeInvoice_negativeAmountNotSent(t *testing.T) {
	cli := failIfSent(t, "/api/merchant/invoice/finalize")

	out, err := cli.FinalizeInvoice(context.Background(),
		&acquiring.FinalizeRequest{InvoiceID: "inv-1", Amount: -1})
	require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
	assert.Nil(t, out)
}

// A zero Amount still leaves the field off the wire: for cancel the
// docs define that as a full refund. Whether zero should be refused
// instead is open in #62; this pins today's behavior so a change to it
// is deliberate.
func TestCancelInvoice_zeroAmountOmitted(t *testing.T) {
	srv := monobanktest.NewServer(t)
	var body string
	srv.Handle(http.MethodPost, "/api/merchant/invoice/cancel",
		monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			body = string(b)
			_, _ = w.Write([]byte(`{"status":"processing","createdDate":"","modifiedDate":""}`))
		}))
	cli := acquiring.New("tok", srv.Option())

	_, err := cli.CancelInvoice(context.Background(), &acquiring.CancelRequest{InvoiceID: "inv-1"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"invoiceId":"inv-1"}`, body)
}
