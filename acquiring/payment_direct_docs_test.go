package acquiring_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// The response sample of payment-direct on monobank.ua/api-docs
// (checked 2026-12-18), nulls included.
const paymentDirectDocsSample = `{
	"invoiceId": "2210012MPLYwJjVUzchj",
	"status": "success",
	"amount": 4200,
	"ccy": 980,
	"createdDate": "2023-01-01T00:00:00Z",
	"modifiedDate": "2023-01-01T00:01:00Z",
	"failureReason": null,
	"tdsUrl": null
}`

// ccy is optional with a default of 980 in both the current docs and
// the ReDoc spec, so a zero Currency stays off the wire.
func TestPaymentDirect_zeroCurrencyLeavesCcyOff(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/invoice/payment-direct", paymentDirectDocsSample)

	_, err := cli.PaymentDirect(context.Background(), &acquiring.PaymentDirectRequest{
		Amount:   4200,
		CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
	})
	require.NoError(t, err)
	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(*body), &got))
	assert.NotContains(t, got, "ccy")
	assert.JSONEq(t, `4200`, string(got["amount"]))

	_, err = cli.PaymentDirect(context.Background(), &acquiring.PaymentDirectRequest{
		Amount:   4200,
		Currency: currency.USD,
		CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
	})
	require.NoError(t, err)
	got = nil
	require.NoError(t, json.Unmarshal([]byte(*body), &got))
	assert.JSONEq(t, `840`, string(got["ccy"]))
}

func TestPaymentDirect_decodesDocsSample(t *testing.T) {
	cli, _ := captureBody(t, "/api/merchant/invoice/payment-direct", paymentDirectDocsSample)

	out, err := cli.PaymentDirect(context.Background(), &acquiring.PaymentDirectRequest{
		Amount:   4200,
		CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
	})
	require.NoError(t, err)
	assert.Equal(t, "2210012MPLYwJjVUzchj", out.InvoiceID)
	assert.Equal(t, acquiring.StatusSuccess, out.Status)
	assert.Equal(t, int64(4200), out.Amount.Minor)
	assert.Equal(t, currency.UAH, out.Amount.Code)
	assert.Equal(t, "2023-01-01T00:00:00Z", out.CreatedDate)
	assert.Equal(t, "2023-01-01T00:01:00Z", out.ModifiedDate)
	assert.Empty(t, out.FailureReason)
	assert.Empty(t, out.TDSUrl)
}
