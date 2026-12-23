package acquiring_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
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

// The bank refuses an amount of zero for debit, hold and the default
// type, and an amount other than zero for verification. A type this SDK
// does not know is left to the bank, except for a negative amount.
func TestCreateInvoice_amountByPaymentType(t *testing.T) {
	cases := []struct {
		name        string
		paymentType acquiring.PaymentType
		amount      int64
		sent        bool
	}{
		{"empty/zero", "", 0, false},
		{"empty/negative", "", -1, false},
		{"empty/positive", "", 1, true},

		{"debit/zero", acquiring.PaymentDebit, 0, false},
		{"debit/negative", acquiring.PaymentDebit, -1, false},
		{"debit/positive", acquiring.PaymentDebit, 1, true},

		{"hold/zero", acquiring.PaymentHold, 0, false},
		{"hold/negative", acquiring.PaymentHold, -1, false},
		{"hold/positive", acquiring.PaymentHold, 1, true},

		{"verification/zero", acquiring.PaymentVerification, 0, true},
		{"verification/negative", acquiring.PaymentVerification, -1, false},
		{"verification/positive", acquiring.PaymentVerification, 1, false},

		{"unknown/zero", acquiring.PaymentType("future"), 0, true},
		{"unknown/negative", acquiring.PaymentType("future"), -1, false},
		{"unknown/positive", acquiring.PaymentType("future"), 1, true},

		// The comparison is exact: a known name in another case, or with
		// a trailing space, is an unknown type here and gets only the
		// negative check. This documents current behaviour; the bank
		// decides what it makes of such a value.
		{"other case/zero", acquiring.PaymentType("Debit"), 0, true},
		{"trailing space/zero", acquiring.PaymentType("debit "), 0, true},
		{"other case/negative", acquiring.PaymentType("Debit"), -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := &acquiring.CreateInvoiceRequest{Amount: tc.amount, PaymentType: tc.paymentType}

			if !tc.sent {
				cli := failIfSent(t, "/api/merchant/invoice/create")

				out, err := cli.CreateInvoice(context.Background(), in)
				require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
				assert.Contains(t, err.Error(), strconv.FormatInt(tc.amount, 10))
				assert.Nil(t, out)

				return
			}

			cli, body := captureBody(t, "/api/merchant/invoice/create",
				`{"invoiceId":"i1","pageUrl":"https://pay/x"}`)

			out, err := cli.CreateInvoice(context.Background(), in)
			require.NoError(t, err)
			assert.Equal(t, "i1", out.InvoiceID)

			var sent struct {
				Amount      *int64 `json:"amount"`
				PaymentType string `json:"paymentType"`
			}
			require.NoError(t, json.Unmarshal([]byte(*body), &sent))
			require.NotNil(t, sent.Amount, "amount must be on the wire, zero included")
			assert.Equal(t, tc.amount, *sent.Amount)
			assert.Equal(t, string(tc.paymentType), sent.PaymentType)
		})
	}
}

// The SDK does not check SaveCardData for verification: the bank does,
// and what it requires there is not the SDK's to decide.
func TestCreateInvoice_verificationWithoutSaveCardDataSent(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/invoice/create",
		`{"invoiceId":"i1","pageUrl":"https://pay/x"}`)

	_, err := cli.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{
		PaymentType: acquiring.PaymentVerification,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"amount":0,"paymentType":"verification"}`, *body)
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
