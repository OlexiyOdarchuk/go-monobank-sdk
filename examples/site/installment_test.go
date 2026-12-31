package site_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// region: client
// newStore makes a client for the test server of the bank. For real orders
// leave WithBaseURL out.
func newStore(storeID, secret string) (*installment.Client, error) {
	return installment.New(storeID, secret, installment.WithBaseURL(installment.BaseURLSandbox))
}

// endregion

// region: create
// createOrder offers the buyer to pay for a laptop bag in 3, 6 or 10 parts.
// storeOrderID is your own number of the order, stored before the call.
func createOrder(ctx context.Context, store *installment.Client, storeOrderID, phone string) (string, error) {
	price := installment.NewMoney(2499, 99) // 2499.99 UAH
	request := &installment.CreateOrderRequest{
		StoreOrderID: storeOrderID,
		ClientPhone:  phone,
		TotalSum:     price,
		Invoice: installment.CreateOrderInvoice{
			Number: storeOrderID,
			Date:   time.Now().Format(time.DateOnly),
			Source: installment.SourceInternet,
		},
		AvailablePrograms: []installment.Program{{AvailablePartsCount: []int{3, 6, 10}}},
		Products:          []installment.Product{{Name: "Laptop bag", Count: 1, Sum: price}},
		ResultCallback:    "https://shop.example/webhooks/monobank/installment",
	}
	order, err := store.CreateOrder(ctx, request)
	if monobank.MayHaveBeenDone(err) {
		// The same StoreOrderID makes no second order: it returns the first one.
		order, err = store.CreateOrder(ctx, request)
	}
	if err != nil {
		return "", err
	}
	return order.OrderID, nil
}

// endregion

// region: handover
// handOver runs when the buyer has agreed to the plan. give hands over the
// goods and remembers that it did, so a second call for the order does nothing.
func handOver(ctx context.Context, store *installment.Client, orderID string, give func() error) error {
	state, err := store.OrderState(ctx, orderID)
	if err != nil {
		return err
	}
	if !state.IsWaitingForStoreConfirm() {
		return nil // too early, refused, or confirmed already
	}
	if err := give(); err != nil {
		return err
	}
	_, err = store.ConfirmOrder(ctx, orderID)
	return err // after an error read OrderState again before you repeat
}

// endregion

// region: callback
// newCallbackHandler receives the bank's messages about orders. changed puts
// the order id into a queue, and a worker calls handOver for it.
func newCallbackHandler(store *installment.Client, changed func(ctx context.Context, orderID string) error, report func(error)) (http.Handler, error) {
	return installment.NewCallbackHandler(installment.CallbackHandlerOptions{
		Client: store,
		OnEvent: func(ctx context.Context, state *installment.OrderStateInfo) error {
			return changed(ctx, state.OrderID)
		},
		OnError: report,
	})
}

// endregion

func TestInstallment(t *testing.T) {
	if _, err := newStore("store", "secret"); err != nil {
		t.Fatal(err)
	}
	s := monobanktest.NewServer(t)
	store, err := installment.New("store", "secret", installment.WithBaseURL(s.URL()))
	if err != nil {
		t.Fatal(err)
	}
	s.Handle("POST", "/api/order/create", monobanktest.Sequence(
		monobanktest.Error(502, "bad gateway"), monobanktest.JSON(`{"order_id":"o-1"}`)))
	id, err := createOrder(t.Context(), store, "order-42", "+380501234564")
	if err != nil || id != "o-1" {
		t.Fatal(id, err)
	}

	const waiting = `{"order_id":"o-1","state":"IN_PROCESS","order_sub_state":"WAITING_FOR_STORE_CONFIRM"}`
	const active = `{"order_id":"o-1","state":"SUCCESS","order_sub_state":"ACTIVE"}`
	answers(t, s, "POST", "/api/order/state", waiting, active)
	answers(t, s, "POST", "/api/order/confirm", active)
	given := 0
	h, err := newCallbackHandler(store, func(ctx context.Context, orderID string) error {
		return handOver(ctx, store, orderID, func() error { given++; return nil })
	}, func(err error) { t.Log(err) })
	if err != nil {
		t.Fatal(err)
	}
	send := func(body, signature string) int {
		r := httptest.NewRequest("POST", "/callback", strings.NewReader(body))
		r.Header.Set(installment.HeaderSignature, signature)
		return deliver(h, r)
	}
	if code := send(waiting, "wrong"); code != 401 || given != 0 {
		t.Fatal(code, given)
	}
	if code := send(waiting, store.Sign([]byte(waiting))); code != 200 || given != 1 {
		t.Fatal(code, given)
	}
	if err := handOver(t.Context(), store, "o-1", func() error { given++; return nil }); err != nil || given != 1 {
		t.Fatal(given, err)
	}
}
