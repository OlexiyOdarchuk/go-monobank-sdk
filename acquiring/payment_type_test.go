package acquiring_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// paymentTypeCalls are the calls whose spec schema lists paymentType
// debit and hold only, each sending the given type with a valid amount.
var paymentTypeCalls = map[string]struct {
	path string
	call func(*acquiring.Client, acquiring.PaymentType, int64) error
}{
	"PaymentDirect": {
		path: "/api/merchant/invoice/payment-direct",
		call: func(c *acquiring.Client, pt acquiring.PaymentType, amount int64) error {
			_, err := c.PaymentDirect(context.Background(), &acquiring.PaymentDirectRequest{
				Amount:      amount,
				PaymentType: pt,
				CardData:    acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
			})
			return err
		},
	},
	"WalletPayment": {
		path: "/api/merchant/wallet/payment",
		call: func(c *acquiring.Client, pt acquiring.PaymentType, amount int64) error {
			_, err := c.WalletPayment(context.Background(), &acquiring.WalletPaymentRequest{
				CardToken:      "tok",
				Amount:         amount,
				Currency:       980,
				InitiationKind: acquiring.InitMerchant,
				PaymentType:    pt,
			})
			return err
		},
	},
}

// The spec lists debit and hold for these two endpoints, so verification
// can only be refused by the bank. It is refused here instead, and with
// its own error: ErrInvalidAmount would blame an amount that may be fine.
func TestPaymentType_verificationRefusedWithoutRequest(t *testing.T) {
	for name, tc := range paymentTypeCalls {
		// Zero is what a verification invoice normally carries, so it
		// shows that the type is judged before the amount.
		for _, amount := range []int64{0, 1} {
			t.Run(fmt.Sprintf("%s/%d", name, amount), func(t *testing.T) {
				cli, n := countingClient(t)

				err := tc.call(cli, acquiring.PaymentVerification, amount)
				require.ErrorIs(t, err, acquiring.ErrInvalidPaymentType)
				assert.NotErrorIs(t, err, acquiring.ErrInvalidAmount)
				assert.Contains(t, err.Error(), "PaymentType", "the message names the field")
				assert.Equal(t, int32(0), n.Load(), "requests sent")
			})
		}
	}
}

// Only verification is refused: the bank may add types, and a value
// this SDK has not heard of must still reach it. The comparison is
// exact, as in CreateInvoice.
func TestPaymentType_otherValuesSentUnchanged(t *testing.T) {
	cases := []struct {
		name        string
		paymentType acquiring.PaymentType
		wire        string // "" means the field is off the wire
	}{
		{"empty", "", ""},
		{"debit", acquiring.PaymentDebit, "debit"},
		{"hold", acquiring.PaymentHold, "hold"},
		{"unknown", acquiring.PaymentType("future"), "future"},
		{"other case", acquiring.PaymentType("Verification"), "Verification"},
	}
	for name, call := range paymentTypeCalls {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				cli, body := captureBody(t, call.path, anyAnswer)

				require.NoError(t, call.call(cli, tc.paymentType, 100))

				var sent map[string]json.RawMessage
				require.NoError(t, json.Unmarshal([]byte(*body), &sent))
				if tc.wire == "" {
					assert.NotContains(t, sent, "paymentType")
					return
				}
				assert.JSONEq(t, `"`+tc.wire+`"`, string(sent["paymentType"]))
			})
		}
	}
}
