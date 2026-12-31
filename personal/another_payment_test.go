package personal

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The id is compared before the status is asked for.
func TestPaymentAnswers_ofAnotherPayment(t *testing.T) {
	for _, body := range []string{`{"paymentId":"MARK","status":"success"}`, `{"paymentId":"MARK"}`} {
		out, err := answering(t, body).PaymentStatus(t.Context(), "p-1")
		require.ErrorContains(t, err, "another payment", body)
		require.NotErrorIs(t, err, monobank.ErrEmptyResponse, body)
		assert.Nil(t, out, body)

		out, err = answering(t, body).CancelPayment(t.Context(), "p-1")
		require.ErrorContains(t, err, "another payment", body)
		require.ErrorContains(t, err, "may be cancelled", body)
		assert.True(t, monobank.MayHaveBeenDone(err))
		assert.NotContains(t, err.Error(), "MARK")
		assert.Nil(t, out, body)
	}
	// Beside an error of the bank only the payment that was asked for counts.
	out, err := answering(t, `{"paymentId":"MARK","status":"success","errCode":"NO"}`).CancelPayment(t.Context(), "p-1")
	require.Error(t, err)
	assert.Nil(t, out)
	out, err = answering(t, `{"paymentId":"p-1","status":"success","errCode":"NO"}`).CancelPayment(t.Context(), "p-1")
	require.Error(t, err)
	assert.NotNil(t, out)
}

// Which of two values the bank means is not known.
func TestPaymentAnswers_repeatedField(t *testing.T) {
	for again, field := range map[string]string{
		`"Status":"MARK"`: "status", `"paymentid":"p-1"`: "paymentId", `"errCode":"","errCode":null`: "errCode",
	} {
		body := `{"paymentId":"p-1","status":"success",` + again + `}`
		out, err := answering(t, body).PaymentStatus(t.Context(), "p-1")
		require.ErrorContains(t, err, `field "`+field+`" is repeated`)
		assert.Nil(t, out)
		out, err = answering(t, body).CancelPayment(t.Context(), "p-1")
		require.ErrorContains(t, err, `field "`+field+`" is repeated`)
		require.ErrorContains(t, err, "may be cancelled")
		assert.True(t, monobank.MayHaveBeenDone(err))
		assert.NotContains(t, err.Error(), "MARK")
		if field == "paymentId" {
			assert.Nil(t, out)
		} else { // the id came once
			require.NotNil(t, out)
			assert.Equal(t, "p-1", out.PaymentID)
		}
	}
	const good = `{"paymentId":"p-1","status":"success","new":1,"new":2}`
	_, err := answering(t, good).PaymentStatus(t.Context(), "p-1")
	require.NoError(t, err)
	_, err = answering(t, good).CancelPayment(t.Context(), "p-1")
	require.NoError(t, err)
}
