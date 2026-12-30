package installment_test

import (
	"encoding/json"
	"io"
	"maps"
	"math"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The expected values below are from the published spec:
//
//	CreateOrderRequest.total_sum  minimum 2 (UAH) in the schema, but
//	                              "minimum 1 UAH" in the text on order errors
//	ReturnRequest.sum             minimum 1 (UAH)
//	Product.count                 minimum 1
//	Product.sum                   minimum 0.01 (UAH)
//
// Only a total_sum that both texts refuse, below 1 UAH, is refused here.

func minimumsOrder() *installment.CreateOrderRequest {
	return &installment.CreateOrderRequest{
		StoreOrderID: "ORD-1",
		ClientPhone:  "+380501234561",
		TotalSum:     installment.MoneyFromKopecks(250000),
		Invoice: installment.CreateOrderInvoice{
			Number: "INV-1", Date: "2026-05-13", Source: installment.SourceInternet,
		},
		AvailablePrograms: []installment.Program{{Type: "payment_installments", AvailablePartsCount: []int{3, 6}}},
		Products:          minimumsProducts(),
	}
}

func minimumsProducts() []installment.Product {
	return []installment.Product{
		{Name: "a", Count: 1, Sum: installment.MoneyFromKopecks(1)},
		{Name: "b", Count: 2, Sum: installment.MoneyFromKopecks(100)},
	}
}

// send makes one call against a fake server and returns the request
// bodies that reached it.
func send(t *testing.T, call func(*installment.Client) error) ([][]byte, error) {
	t.Helper()
	bodies := make(chan []byte, 8)
	cli, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- b
		if r.URL.Path != "/api/order/return" {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = w.Write([]byte(`{"order_id":"o","id":"o","status":"OK"}`))
	})
	err := call(cli)
	var got [][]byte
	for len(bodies) > 0 {
		got = append(got, <-bodies)
	}

	return got, err
}

func assertBelowMinimum(t *testing.T, field string, call func(*installment.Client) error) {
	t.Helper()
	sent, err := send(t, call)
	require.ErrorIs(t, err, installment.ErrBelowMinimum)
	assert.Contains(t, err.Error(), ": "+field+" must be at least ")
	var apiErr *installment.APIError
	assert.NotErrorAs(t, err, &apiErr)
	assert.Empty(t, sent, "a refused request is not sent")
}

// assertSentUnchanged checks that the body sent is in, except for a group
// with every field empty, which is left out.
func assertSentUnchanged(t *testing.T, in any, call func(*installment.Client) error) {
	t.Helper()
	b, err := json.Marshal(in)
	require.NoError(t, err)
	fields := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(b, &fields))
	maps.DeleteFunc(fields, func(_ string, v json.RawMessage) bool { return string(v) == "{}" })
	want, err := json.Marshal(fields)
	require.NoError(t, err)
	sent, err := send(t, call)
	require.NoError(t, err)
	require.Len(t, sent, 1)
	assert.JSONEq(t, string(want), string(sent[0]))
}

func TestCreateOrder_totalSumMinimum(t *testing.T) {
	in := minimumsOrder()
	call := func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), in)) }
	for _, kopecks := range []int64{math.MinInt64, -100, 0, 99} {
		in.TotalSum = installment.MoneyFromKopecks(kopecks)
		assertBelowMinimum(t, "total_sum", call)
	}
	// 1.00 to 1.99 is where the spec disagrees with itself: the bank decides.
	for _, kopecks := range []int64{100, 101, 199, 200, math.MaxInt64} {
		in.TotalSum = installment.MoneyFromKopecks(kopecks)
		assertSentUnchanged(t, in, call)
	}
}

func TestReturnOrder_sumMinimum(t *testing.T) {
	in := &installment.ReturnRequest{OrderID: "o", StoreReturnID: "RET-1", ReturnMoneyToCard: true}
	call := func(c *installment.Client) error { return errOf(c.ReturnOrder(t.Context(), in)) }
	for _, kopecks := range []int64{math.MinInt64, -100, 0, 99} {
		in.Sum = installment.MoneyFromKopecks(kopecks)
		assertBelowMinimum(t, "sum", call)
	}
	for _, kopecks := range []int64{100, 101, math.MaxInt64} {
		in.Sum = installment.MoneyFromKopecks(kopecks)
		assertSentUnchanged(t, in, call)
	}
}

// A QR cart holds the same Product schema as an order.
func TestProductMinimums(t *testing.T) {
	products := minimumsProducts()
	order := minimumsOrder()
	order.Products = products
	cart := validCart()
	cart.Products = products
	methods := []struct {
		name string
		in   any
		call func(*installment.Client) error
	}{
		{"CreateOrder", order, func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), order)) }},
		{"CreateQRCartWithResponse", cart, func(c *installment.Client) error {
			return errOf(c.CreateQRCartWithResponse(t.Context(), cart))
		}},
		{"CreateQRCart", cart, func(c *installment.Client) error {
			return c.CreateQRCart(t.Context(), cart)
		}},
	}
	for _, m := range methods {
		t.Run(m.name, func(t *testing.T) {
			assertSentUnchanged(t, m.in, m.call)
			for i, prefix := range []string{"products[0]", "products[1]"} {
				valid := products[i]
				for _, count := range []int{math.MinInt, -1, 0} {
					products[i].Count = count
					assertBelowMinimum(t, prefix+".count", m.call)
				}
				products[i] = valid
				for _, kopecks := range []int64{math.MinInt64, -1, 0} {
					products[i].Sum = installment.MoneyFromKopecks(kopecks)
					assertBelowMinimum(t, prefix+".sum", m.call)
				}
				products[i] = valid
			}
		})
	}
}

func TestBelowMinimumErrorHasNoValue(t *testing.T) {
	in := minimumsOrder()
	in.Products[0] = installment.Product{Name: "Їжак", Count: -987654, Sum: installment.NewMoney(1, 0)}
	_, err := send(t, func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), in)) })
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "987654")
	assert.NotContains(t, err.Error(), "Їжак")

	in = minimumsOrder()
	in.TotalSum = installment.MoneyFromKopecks(-987654)
	_, err = send(t, func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), in)) })
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "9876")
}
