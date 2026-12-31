package acquiring_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// countingClient returns a client whose server counts every request and
// answers each with an empty JSON object. opts are added to its options.
func countingClient(t *testing.T, opts ...monobank.Option) (*acquiring.Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		_, _ = w.Write([]byte(anyAnswer))
	}))
	t.Cleanup(srv.Close)

	opts = append([]monobank.Option{monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client())}, opts...)

	return acquiring.New("tok", opts...), &n
}

// amountCalls are the calls that need a positive amount, each sending
// the given amount.
var amountCalls = map[string]func(*acquiring.Client, int64) error{
	"PaymentDirect": func(c *acquiring.Client, a int64) error {
		_, err := c.PaymentDirect(context.Background(), &acquiring.PaymentDirectRequest{
			Amount: a, CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
		})
		return err
	},
	"SyncPayment": func(c *acquiring.Client, a int64) error {
		_, err := c.SyncPayment(context.Background(), &acquiring.SyncPaymentRequest{
			Amount: a, Currency: 980, CardData: &acquiring.SyncCardData{},
		})
		return err
	},
	"WalletPayment": func(c *acquiring.Client, a int64) error {
		_, err := c.WalletPayment(context.Background(), &acquiring.WalletPaymentRequest{
			CardToken: "tok", Amount: a, Currency: 980, InitiationKind: acquiring.InitMerchant,
		})
		return err
	},
	"SubscriptionCreate": func(c *acquiring.Client, a int64) error {
		_, err := c.SubscriptionCreate(context.Background(), &acquiring.SubscriptionCreateRequest{Amount: a, Interval: "1m"})
		return err
	},
	"POSTransactionCancel": func(c *acquiring.Client, a int64) error {
		return c.POSTransactionCancel(context.Background(), &acquiring.POSTransactionCancelRequest{RRN: "rrn-1", Amount: a})
	},
	"POSTransactionCancelWithResponse": func(c *acquiring.Client, a int64) error {
		_, err := c.POSTransactionCancelWithResponse(context.Background(),
			&acquiring.POSTransactionCancelRequest{RRN: "rrn-1", Amount: a})
		return err
	},
}

func TestAmountCheck_rejectsZeroAndNegativeWithoutRequest(t *testing.T) {
	for name, call := range amountCalls {
		for _, amount := range []int64{-1, 0} {
			t.Run(fmt.Sprintf("%s/%d", name, amount), func(t *testing.T) {
				cli, n := countingClient(t)

				err := call(cli, amount)
				require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
				assert.Equal(t, int32(0), n.Load(), "requests sent")
			})
		}
	}
}

func TestAmountCheck_positiveAmountIsSent(t *testing.T) {
	for name, call := range amountCalls {
		t.Run(name, func(t *testing.T) {
			cli, n := countingClient(t)

			require.NoError(t, call(cli, 1))
			assert.Equal(t, int32(1), n.Load(), "requests sent")
		})
	}
}

func TestSubscriptionEdit_rejectsNegativeRefundWithoutRequest(t *testing.T) {
	cli, n := countingClient(t)

	err := cli.SubscriptionEdit(context.Background(), &acquiring.SubscriptionEditRequest{
		SubscriptionID: "sub-1", Action: acquiring.SubscriptionCancel, RefundAmount: -1,
	})
	require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
	assert.Equal(t, int32(0), n.Load(), "requests sent")
}

func TestSubscriptionEdit_zeroRefundMeansNoRefund(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/subscription/edit", `{}`)

	err := cli.SubscriptionEdit(context.Background(), &acquiring.SubscriptionEditRequest{
		SubscriptionID: "sub-1", Action: acquiring.SubscriptionCancel,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"subscriptionId":"sub-1","action":"cancel"}`, *body)
}

func TestSubscriptionEdit_sendsPositiveRefund(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/subscription/edit", `{}`)

	err := cli.SubscriptionEdit(context.Background(), &acquiring.SubscriptionEditRequest{
		SubscriptionID: "sub-1", Action: acquiring.SubscriptionCancel, RefundAmount: 500,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"subscriptionId":"sub-1","action":"cancel","refundAmount":500}`, *body)
}
