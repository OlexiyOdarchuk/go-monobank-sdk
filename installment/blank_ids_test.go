package installment_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The expected values below are from the published spec:
//
//	RequestWithOrderIdentifier.order_id  required, format uuid
//	ReturnRequest
//	  .order_id         required, format uuid
//	  .sum              required, minimum 1
//	  .store_return_id  required, minLength 1
//	ReturnAdditionalParams.nds           optional, no limit
//
// The SDK's own rules: an id is not whitespace only, and nds is not
// negative. That an order_id is a UUID is left to the bank.

func validReturn() *installment.ReturnRequest {
	return &installment.ReturnRequest{
		OrderID: testUUID, Sum: installment.NewMoney(1, 0), StoreReturnID: "RET-1", ReturnMoneyToCard: true,
	}
}

func returnOrder(t *testing.T, in *installment.ReturnRequest) func(*installment.Client) error {
	t.Helper()

	return func(c *installment.Client) error { return errOf(c.ReturnOrder(t.Context(), in)) }
}

// acceptedIDs are not blank: one character is enough, and whitespace
// around it is sent as it is.
var acceptedIDs = []string{"o", "0", "ї", " o ", "\u00a0o\n", testUUID}

func TestOrderIDCalls_blank(t *testing.T) {
	ctx := t.Context()
	for name, call := range map[string]func(*installment.Client, string) error{
		"OrderState":   func(c *installment.Client, id string) error { return errOf(c.OrderState(ctx, id)) },
		"ConfirmOrder": func(c *installment.Client, id string) error { return errOf(c.ConfirmOrder(ctx, id)) },
		"RejectOrder":  func(c *installment.Client, id string) error { return errOf(c.RejectOrder(ctx, id)) },
		"OrderInfo":    func(c *installment.Client, id string) error { return errOf(c.OrderInfo(ctx, id)) },
		"OrderData":    func(c *installment.Client, id string) error { return errOf(c.OrderData(ctx, id)) },
		"CheckPaid":    func(c *installment.Client, id string) error { return errOf(c.CheckPaid(ctx, id)) },
	} {
		t.Run(name, func(t *testing.T) {
			for _, id := range blanksAnd("") {
				sent, err := send(t, func(c *installment.Client) error { return call(c, id) })
				require.ErrorIs(t, err, installment.ErrEmptyOrderID, "%q", id)
				require.Empty(t, sent, "%q", id)
			}
			// The answer of the fake server is not checked, only what it got.
			for _, id := range acceptedIDs {
				sent, err := send(t, func(c *installment.Client) error { return call(c, id) })
				require.NotErrorIs(t, err, installment.ErrEmptyOrderID, "%q", id)
				require.Len(t, sent, 1, "%q", id)
				var got struct {
					OrderID string `json:"order_id"`
				}
				require.NoError(t, json.Unmarshal(sent[0], &got))
				require.Equal(t, id, got.OrderID)
			}
		})
	}
}

func TestReturnOrder_blankIDs(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
		set  func(*installment.ReturnRequest, string)
	}{
		{"OrderID", installment.ErrEmptyOrderID, func(in *installment.ReturnRequest, s string) { in.OrderID = s }},
		{"StoreReturnID", installment.ErrEmptyStoreReturnID, func(in *installment.ReturnRequest, s string) { in.StoreReturnID = s }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range blanksAnd("") {
				in := validReturn()
				tc.set(in, id)
				sent, err := send(t, returnOrder(t, in))
				require.ErrorIs(t, err, tc.want, "%q", id)
				require.Empty(t, sent, "%q", id)
			}
			for _, id := range acceptedIDs {
				in := validReturn()
				tc.set(in, id)
				assertSentUnchanged(t, in, returnOrder(t, in))
			}
		})
	}
}

func TestReturnOrder_ndsNotNegative(t *testing.T) {
	in := validReturn()
	for _, kopecks := range []int64{math.MinInt64, -100, -1} {
		nds := installment.MoneyFromKopecks(kopecks)
		in.AdditionalParams = &installment.ReturnAdditionalParams{NDS: &nds}
		assertBelowMinimum(t, "additional_params.nds", returnOrder(t, in))
	}
	for _, kopecks := range []int64{0, 1, math.MaxInt64} {
		nds := installment.MoneyFromKopecks(kopecks)
		in.AdditionalParams = &installment.ReturnAdditionalParams{NDS: &nds}
		assertSentUnchanged(t, in, returnOrder(t, in))
	}
	in.AdditionalParams = &installment.ReturnAdditionalParams{}
	assertSentUnchanged(t, in, returnOrder(t, in))
}

// The godoc of ReturnOrder promises this order. Every field is wrong at
// first, and they are put right one at a time.
func TestReturnOrder_checkOrder(t *testing.T) {
	sent, err := send(t, returnOrder(t, nil))
	require.ErrorIs(t, err, installment.ErrNilRequest)
	assert.Empty(t, sent)

	nds := installment.MoneyFromKopecks(-1)
	in := &installment.ReturnRequest{AdditionalParams: &installment.ReturnAdditionalParams{NDS: &nds}}
	for _, step := range []struct {
		want string
		fix  func()
	}{
		{"installment: order ID is empty", func() { in.OrderID = "o" }},
		{"installment: store return ID is empty", func() { in.StoreReturnID = "r" }},
		{"installment: value is below the minimum: sum must be at least 1.00 UAH", func() { in.Sum = installment.NewMoney(1, 0) }},
		{"installment: value is below the minimum: additional_params.nds must be at least 0.00 UAH", func() { nds.Kopecks = 0 }},
	} {
		sent, err := send(t, returnOrder(t, in))
		require.EqualError(t, err, step.want)
		require.Empty(t, sent)
		step.fix()
	}
	assertSentUnchanged(t, in, returnOrder(t, in))
}
