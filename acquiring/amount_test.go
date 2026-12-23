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

const refundInvoiceID = "inv-1"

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
		&acquiring.CancelRequest{InvoiceID: refundInvoiceID, Amount: -100})
	require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
	assert.Nil(t, out)
}

func TestFinalizeInvoice_negativeAmountNotSent(t *testing.T) {
	cli := failIfSent(t, "/api/merchant/invoice/finalize")

	out, err := cli.FinalizeInvoice(context.Background(),
		&acquiring.FinalizeRequest{InvoiceID: refundInvoiceID, Amount: -1})
	require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
	assert.Nil(t, out)
}

func TestCreateInvoice_negativeAmountNotSent(t *testing.T) {
	cli := failIfSent(t, "/api/merchant/invoice/create")

	out, err := cli.CreateInvoice(context.Background(),
		&acquiring.CreateInvoiceRequest{Amount: -1})
	require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
	assert.Nil(t, out)
}

// A zero Amount is valid on invoice/create: the docs require it for card
// verification, so it must still be sent rather than refused.
func TestCreateInvoice_zeroAmountSentForVerification(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/invoice/create",
		`{"invoiceId":"i1","pageUrl":"https://pay/x"}`)

	out, err := cli.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{
		Amount:       0,
		PaymentType:  acquiring.PaymentVerification,
		SaveCardData: &acquiring.SaveCardData{SaveCard: true},
	})
	require.NoError(t, err)
	assert.Equal(t, "i1", out.InvoiceID)
	assert.JSONEq(t, `{"amount":0,"paymentType":"verification","saveCardData":{"saveCard":true}}`, *body)
}

// A zero Amount still leaves the field off the wire: for cancel the
// docs define that as a full refund. The maintainer kept this (#103)
// and added CancelInvoicePartial, which refuses zero; this pins
// CancelInvoice's behavior so a change to it is deliberate.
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

	_, err := cli.CancelInvoice(context.Background(), &acquiring.CancelRequest{InvoiceID: refundInvoiceID})
	require.NoError(t, err)
	assert.JSONEq(t, `{"invoiceId":"`+refundInvoiceID+`"}`, body)
}
