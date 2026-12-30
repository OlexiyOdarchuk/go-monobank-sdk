package acquiring_test

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// The text of a refusal names the field and, in a basket, the position of
// the line, and holds none of the values the caller gave: a name can be
// personal data and an amount only repeats what the caller has. Each case
// puts a marker in the field that is refused and in the fields around it,
// and the text must hold none of them while the sentinel still matches.

const (
	markerName   = "MARKER-NAME-9f3a"
	markerAmount = int64(7342951)
	markerText   = "7342951"
)

func TestBasketItemValidate_errorTextHoldsNoValue(t *testing.T) {
	cases := []struct {
		name  string
		item  acquiring.BasketItem
		want  error
		field string // what the text must name
		never []string
	}{
		{
			"code", acquiring.BasketItem{Name: markerName, Qty: 1, Sum: 100},
			acquiring.ErrBasketCode, "code", []string{markerName},
		},
		{
			"qty", acquiring.BasketItem{Name: markerName, Code: "c", Qty: -7342.5, Sum: 100},
			acquiring.ErrBasketQty, "qty", []string{markerName, "7342.5"},
		},
		{
			"qty NaN", acquiring.BasketItem{Name: markerName, Code: "c", Qty: math.NaN(), Sum: 100},
			acquiring.ErrBasketQty, "qty", []string{markerName, "NaN"},
		},
		{
			"qty +Inf", acquiring.BasketItem{Name: markerName, Code: "c", Qty: math.Inf(1), Sum: 100},
			acquiring.ErrBasketQty, "finite", []string{markerName, "Inf"},
		},
		{
			"sum", acquiring.BasketItem{Name: markerName, Code: "c", Qty: 1, Sum: -987654321},
			acquiring.ErrBasketSum, "sum", []string{markerName, "987654321"},
		},
		{
			"overflow", acquiring.BasketItem{Name: markerName, Code: "c", Qty: 4611686018427387904, Sum: 9876543210},
			acquiring.ErrBasketOverflow, "overflow", []string{markerName, "9876543210", "4.611686018427388e+18"},
		},
		{
			"total, one rounding", acquiring.BasketItem{Name: markerName, Code: "c", Qty: 2, Sum: 2100, Total: 5555123},
			acquiring.ErrBasketTotal, "total", []string{markerName, "5555123", "4200", "rounded"},
		},
		{
			"total, two roundings", acquiring.BasketItem{Name: markerName, Code: "c", Qty: 0.285, Sum: 1000001, Total: 777123},
			acquiring.ErrBasketTotal, "rounded down or up", []string{markerName, "777123", "285000", "285001"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.item.Validate()

			require.ErrorIs(t, err, tc.want)
			assert.Contains(t, err.Error(), tc.field)
			for _, v := range tc.never {
				assert.NotContains(t, err.Error(), v)
			}
		})
	}
}

// The builder knows where the line would go, so it adds the position, counted
// from 0 as in BasketOrder[i], and still not the name.
func TestBasket_errorTextNamesThePositionNotTheValue(t *testing.T) {
	good := func(name string) acquiring.BasketItem {
		return acquiring.BasketItem{Name: name, Code: "c", Qty: 1, Sum: 100}
	}

	t.Run("AddItem", func(t *testing.T) {
		b := acquiring.NewBasket().
			AddItem(markerName+"-a", "c", 1, 100).
			AddItem(markerName+"-b", "c", 1, 100).
			AddItem(markerName+"-c", "", 1, 100)

		err := b.Err()
		require.ErrorIs(t, err, acquiring.ErrBasketCode)
		assert.Contains(t, err.Error(), "item 2")
		assert.NotContains(t, err.Error(), markerName)
	})

	t.Run("Add", func(t *testing.T) {
		bad := good(markerName)
		bad.Sum = -987654321
		b := acquiring.NewBasket().Add(good("a")).Add(bad)

		err := b.Err()
		require.ErrorIs(t, err, acquiring.ErrBasketSum)
		assert.Contains(t, err.Error(), "item 1")
		assert.NotContains(t, err.Error(), markerName)
		assert.NotContains(t, err.Error(), "987654321")
	})

	t.Run("the first line", func(t *testing.T) {
		b := acquiring.NewBasket().AddItem(markerName, "", 1, 100)

		require.ErrorIs(t, b.Err(), acquiring.ErrBasketCode)
		assert.Contains(t, b.Err().Error(), "item 0")
	})

	t.Run("total past int64", func(t *testing.T) {
		big := acquiring.BasketItem{Name: markerName, Code: "c", Qty: 1, Sum: 5000000000000000123}
		b := acquiring.NewBasket().Add(big).Add(big)

		err := b.Err()
		require.ErrorIs(t, err, acquiring.ErrBasketOverflow)
		assert.Contains(t, err.Error(), "item 1")
		assert.NotContains(t, err.Error(), markerName)
		assert.NotContains(t, err.Error(), "5000000000000000123")
		assert.NotContains(t, err.Error(), "5000000000000000", "the basket total so far")
	})

	t.Run("Build, totals that do not add up", func(t *testing.T) {
		b := acquiring.NewBasket().AddItem(markerName, "c", 2, 2100)
		require.NoError(t, b.Err())

		_, err := b.Build(markerAmount)
		require.ErrorIs(t, err, acquiring.ErrBasketTotal)
		assert.Contains(t, err.Error(), "invoice amount")
		assert.NotContains(t, err.Error(), markerText)
		assert.NotContains(t, err.Error(), "4200", "the sum of the lines")
		assert.NotContains(t, err.Error(), markerName)
	})
}

// Amount refusals name the request field and the rule. The caller's number is
// not in the text; for a zero there is no marker, so the text is also checked
// for the "got" of the old form.
func TestAmountRefusals_errorTextHoldsNoValue(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		amount int64
		call   func(c *acquiring.Client, amount int64) error
		field  string
	}{
		{"CancelInvoice", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: "i", Amount: a})
			return err
		}, "CancelRequest.Amount"},
		{"FinalizeInvoice", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.FinalizeInvoice(ctx, &acquiring.FinalizeRequest{InvoiceID: "i", Amount: a})
			return err
		}, "FinalizeRequest.Amount"},
		{"CancelInvoicePartial negative", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: "i", Amount: a})
			return err
		}, "PartialCancelRequest.Amount"},
		{"CancelInvoicePartial zero", 0, func(c *acquiring.Client, a int64) error {
			_, err := c.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{InvoiceID: "i", Amount: a})
			return err
		}, "PartialCancelRequest.Amount"},
		{"FinalizeInvoicePartial negative", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: "i", Amount: a})
			return err
		}, "PartialFinalizeRequest.Amount"},
		{"FinalizeInvoicePartial zero", 0, func(c *acquiring.Client, a int64) error {
			_, err := c.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{InvoiceID: "i", Amount: a})
			return err
		}, "PartialFinalizeRequest.Amount"},
		{"CreateInvoice debit negative", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: a, PaymentType: acquiring.PaymentDebit})
			return err
		}, "CreateInvoiceRequest.Amount"},
		{"CreateInvoice zero", 0, func(c *acquiring.Client, a int64) error {
			_, err := c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: a})
			return err
		}, "CreateInvoiceRequest.Amount"},
		{"CreateInvoice verification", markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
				Amount: a, PaymentType: acquiring.PaymentVerification,
				SaveCardData: &acquiring.SaveCardData{SaveCard: true},
			})
			return err
		}, "CreateInvoiceRequest.Amount"},
		{"CreateInvoice unknown type", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: a, PaymentType: "future"})
			return err
		}, "CreateInvoiceRequest.Amount"},
		{"PaymentDirect", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{Amount: a})
			return err
		}, "PaymentDirectRequest.Amount"},
		{"WalletPayment", 0, func(c *acquiring.Client, a int64) error {
			_, err := c.WalletPayment(ctx, &acquiring.WalletPaymentRequest{Amount: a})
			return err
		}, "WalletPaymentRequest.Amount"},
		{"SyncPayment", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.SyncPayment(ctx, &acquiring.SyncPaymentRequest{Amount: a})
			return err
		}, "SyncPaymentRequest.Amount"},
		{"POSTransactionCancel", -markerAmount, func(c *acquiring.Client, a int64) error {
			return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: "r", Amount: a})
		}, "POSTransactionCancelRequest.Amount"},
		{"SubscriptionCreate", -markerAmount, func(c *acquiring.Client, a int64) error {
			_, err := c.SubscriptionCreate(ctx, &acquiring.SubscriptionCreateRequest{Amount: a, Interval: "1m"})
			return err
		}, "SubscriptionCreateRequest.Amount"},
		{"SubscriptionEdit", -markerAmount, func(c *acquiring.Client, a int64) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{
				SubscriptionID: "s", Action: acquiring.SubscriptionCancel, RefundAmount: a,
			})
		}, "SubscriptionEditRequest.RefundAmount"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cli, sent := countingClient(t)

			err := tc.call(cli, tc.amount)

			require.ErrorIs(t, err, acquiring.ErrInvalidAmount)
			assert.Contains(t, err.Error(), tc.field)
			assert.NotContains(t, err.Error(), markerText)
			assert.NotContains(t, err.Error(), "got ")
			assert.NotContains(t, err.Error(), "future", "the payment type the caller gave")
			assert.Equal(t, int32(0), sent.Load(), "requests sent")
		})
	}
}

// The refused type is always the SDK's own constant, so there is no caller
// value to hide here; the text still must not be built from the argument, so
// it cannot grow to hold one.
func TestPaymentDirectAndWallet_paymentTypeRefusalNamesTheField(t *testing.T) {
	cli, sent := countingClient(t)
	ctx := context.Background()

	_, errDirect := cli.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{
		Amount: markerAmount, PaymentType: acquiring.PaymentVerification,
	})
	_, errWallet := cli.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
		Amount: markerAmount, PaymentType: acquiring.PaymentVerification,
	})

	for _, err := range []error{errDirect, errWallet} {
		require.ErrorIs(t, err, acquiring.ErrInvalidPaymentType)
		assert.Contains(t, err.Error(), "PaymentType")
		assert.NotContains(t, err.Error(), `"`, "no quoted value")
		assert.NotContains(t, err.Error(), markerText)
	}
	assert.Equal(t, int32(0), sent.Load(), "requests sent")
}

// from and to are caller values like any other.
func TestStatement_periodErrorTextHoldsNoValue(t *testing.T) {
	cli, sent := countingClient(t)
	ctx := context.Background()
	to := time.Date(2030, 2, 3, 4, 5, 6, 0, time.UTC)
	farPast := time.Date(1960, 3, 7, 12, 34, 56, 0, time.UTC)
	later := time.Date(2031, 5, 17, 18, 19, 20, 0, time.UTC)

	_, errPast := cli.Statement(ctx, farPast, time.Time{}, "")
	_, errOrder := cli.Statement(ctx, later, to, "")
	_, errZero := cli.Statement(ctx, time.Time{}, to, "")

	require.ErrorIs(t, errPast, acquiring.ErrInvalidPeriod)
	require.ErrorIs(t, errOrder, acquiring.ErrInvalidPeriod)
	require.ErrorIs(t, errZero, acquiring.ErrInvalidPeriod)
	for _, v := range []string{"1960", "2031", "2030", "T12:34:56", "T18:19:20", "T04:05:06"} {
		assert.NotContains(t, errPast.Error(), v)
		assert.NotContains(t, errOrder.Error(), v)
	}
	assert.Contains(t, errPast.Error(), "from")
	assert.Contains(t, errOrder.Error(), "from")
	assert.Contains(t, errOrder.Error(), "to")
	assert.Equal(t, int32(0), sent.Load(), "requests sent")
}
