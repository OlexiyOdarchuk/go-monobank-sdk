package acquiring_test

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// captureBody registers path on a fake server that records the request
// body and answers with resp.
func captureBody(t *testing.T, path, resp string) (cli *acquiring.Client, body *string) {
	t.Helper()
	srv := monobanktest.NewServer(t)
	body = new(string)
	srv.Handle(http.MethodPost, path,
		monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			*body = string(b)
			_, _ = w.Write([]byte(resp))
		}))

	return acquiring.New("tok", srv.Option()), body
}

func TestCancelInvoicePartial_sendsAmount(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/invoice/cancel",
		`{"status":"processing","createdDate":"","modifiedDate":""}`)

	out, err := cli.CancelInvoicePartial(context.Background(), &acquiring.PartialCancelRequest{
		InvoiceID: refundInvoiceID,
		ExtRef:    "refund-1",
		Amount:    2500,
		Items:     []acquiring.CancelItem{{Name: "Кава", Qty: 1, Sum: 2500, Code: "SKU-1"}},
	})
	require.NoError(t, err)
	assert.Equal(t, acquiring.StatusProcessing, out.Status)
	assert.JSONEq(t, `{"invoiceId":"inv-1","extRef":"refund-1","amount":2500,`+
		`"items":[{"name":"Кава","qty":1,"sum":2500,"code":"SKU-1"}]}`, *body)
}

func TestFinalizeInvoicePartial_sendsAmount(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/invoice/finalize", `{"status":"success"}`)

	out, err := cli.FinalizeInvoicePartial(context.Background(), &acquiring.PartialFinalizeRequest{
		InvoiceID: refundInvoiceID,
		Amount:    8000,
	})
	require.NoError(t, err)
	assert.Equal(t, acquiring.StatusSuccess, out.Status)
	assert.JSONEq(t, `{"invoiceId":"inv-1","amount":8000}`, *body)
}

// Zero would be a full refund or capture on the wire, so it must never
// leave the client; nor may a negative amount.
func TestPartialAmount_notPositiveNotSent(t *testing.T) {
	for _, amount := range []int64{0, -1, -2500} {
		cancel := failIfSent(t, "/api/merchant/invoice/cancel")
		out, err := cancel.CancelInvoicePartial(context.Background(),
			&acquiring.PartialCancelRequest{InvoiceID: refundInvoiceID, ExtRef: "r", Amount: amount})
		require.ErrorIs(t, err, acquiring.ErrInvalidAmount, amount)
		assert.Nil(t, out)

		finalize := failIfSent(t, "/api/merchant/invoice/finalize")
		fout, err := finalize.FinalizeInvoicePartial(context.Background(),
			&acquiring.PartialFinalizeRequest{InvoiceID: refundInvoiceID, Amount: amount})
		require.ErrorIs(t, err, acquiring.ErrInvalidAmount, amount)
		assert.Nil(t, fout)
	}
}

func TestPartialAmount_badRequestNotSent(t *testing.T) {
	cancel := failIfSent(t, "/api/merchant/invoice/cancel")
	_, err := cancel.CancelInvoicePartial(context.Background(), nil)
	require.ErrorIs(t, err, acquiring.ErrNilRequest)
	_, err = cancel.CancelInvoicePartial(context.Background(), &acquiring.PartialCancelRequest{Amount: 100})
	require.ErrorIs(t, err, acquiring.ErrEmptyID)

	finalize := failIfSent(t, "/api/merchant/invoice/finalize")
	_, err = finalize.FinalizeInvoicePartial(context.Background(), nil)
	require.ErrorIs(t, err, acquiring.ErrNilRequest)
	_, err = finalize.FinalizeInvoicePartial(context.Background(), &acquiring.PartialFinalizeRequest{Amount: 100})
	require.ErrorIs(t, err, acquiring.ErrEmptyID)
}

func TestPartialAmount_apiError(t *testing.T) {
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodPost, "/api/merchant/invoice/cancel",
		monobanktest.ErrorWithCode(http.StatusBadRequest, "WRONG_CANCEL_AMOUNT", "wrong amount"))
	srv.Handle(http.MethodPost, "/api/merchant/invoice/finalize",
		monobanktest.ErrorWithCode(http.StatusBadRequest, "BAD_REQUEST", "bad request"))
	cli := acquiring.New("tok", srv.Option())

	var apiErr *monobank.APIError
	_, err := cli.CancelInvoicePartial(context.Background(),
		&acquiring.PartialCancelRequest{InvoiceID: refundInvoiceID, Amount: 100})
	require.ErrorAs(t, err, &apiErr)
	assert.True(t, acquiring.IsBadRequest(err))

	_, err = cli.FinalizeInvoicePartial(context.Background(),
		&acquiring.PartialFinalizeRequest{InvoiceID: refundInvoiceID, Amount: 100})
	require.ErrorAs(t, err, &apiErr)
	assert.True(t, acquiring.IsBadRequest(err))
}
