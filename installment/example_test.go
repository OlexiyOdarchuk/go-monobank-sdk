package installment_test

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

func ExampleNew() {
	cli, err := installment.New(
		os.Getenv("CHAST_STORE_ID"),
		os.Getenv("CHAST_SECRET"),
	)
	if err != nil {
		log.Fatal(err)
	}

	resp, err := cli.CreateOrder(context.Background(), &installment.CreateOrderRequest{
		// Fill in StoreOrderID, TotalSum, Products, ClientPhone etc. — see godoc.
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("orderId=%s\n", resp.OrderID)

	// Poll until a terminal state — see examples/installment.
	state, err := cli.OrderState(context.Background(), resp.OrderID)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("state=%s\n", state.State)
}

// The bank sends a callback as a POST to result_callback, with a body
// like
//
//	{"order_id":"fa4a8249-336e-4e6d-9b85-79bc8be62377","state":"IN_PROCESS","order_sub_state":"WAITING_FOR_STORE_CONFIRM"}
//
// and the HMAC-SHA256 signature of that body in the signature header.
// Verify the signature over the raw body before parsing it; on a
// mismatch, respond with 401, not 200.
func ExampleClient_VerifyCallback() {
	cli, err := installment.New(
		os.Getenv("CHAST_STORE_ID"),
		os.Getenv("CHAST_SECRET"),
	)
	if err != nil {
		log.Fatal(err)
	}

	http.HandleFunc("POST /installment/callback", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, "cannot read body", http.StatusBadRequest)
			return
		}
		if err := cli.VerifyCallback(body, r.Header.Get(installment.HeaderSignature)); err != nil {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}

		callback, err := installment.ParseCallback(body)
		if err != nil {
			http.Error(w, "invalid callback", http.StatusBadRequest)
			return
		}
		log.Printf("order_id=%s state=%s order_sub_state=%s",
			callback.OrderID, callback.State, callback.OrderSubState)
	})
}

// A ready handler does the same: it verifies the signature over the raw
// body, parses it and passes it to OnEvent. OnEvent here only records the
// order for a worker, which confirms it with the bank before the goods
// are handed over; the callback is answered at once.
func ExampleNewCallbackHandler() {
	cli, err := installment.New(
		os.Getenv("CHAST_STORE_ID"),
		os.Getenv("CHAST_SECRET"),
	)
	if err != nil {
		log.Fatal(err)
	}

	toConfirm := make(chan string, 100)
	h, err := installment.NewCallbackHandler(installment.CallbackHandlerOptions{
		Client: cli,
		OnEvent: func(ctx context.Context, info *installment.OrderStateInfo) error {
			if info.OrderSubState != installment.SubWaitingForStoreConfirm {
				return nil
			}
			select {
			case toConfirm <- info.OrderID:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		OnError: func(err error) { log.Print(err) },
	})
	if err != nil {
		log.Fatal(err)
	}
	http.Handle("POST /installment/callback", h)

	go func() {
		for orderID := range toConfirm {
			// The bank's answer, not the callback, says whether the order
			// is now active.
			state, err := cli.ConfirmOrder(context.Background(), orderID)
			if err != nil {
				log.Print(err)

				continue
			}
			if state.State.IsSuccess() {
				log.Printf("order %s is active: hand over the goods", orderID)
			}
		}
	}()
}
