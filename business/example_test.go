package business_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

func ExampleNew() {
	cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))

	accs, err := cli.Accounts(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	for _, a := range accs {
		fmt.Printf("%s · %.2f %s\n", a.IBAN, a.Balance, currency.Code(a.Currency))
	}
}

func ExampleClient_PreparePayment() {
	cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))

	// Idempotency-Key must be a fresh UUID v4 for each new payment
	// attempt — retrying with the same key is safe.
	key, err := business.NewIdempotencyKey()
	if err != nil {
		log.Fatal(err)
	}
	payment := &business.PaymentRequest{
		SenderIBAN: "UA293220010000026000000000001",
		Receiver: business.PaymentReceiver{
			IBAN:   "UA293220010000026002700000001",
			EDRPOU: "12345678",
			Name:   `ТОВ "Контрагент"`,
		},
		Destination:       "оплата за послуги згідно рах. №42",
		Amount:            100_000, // 1000.00 UAH in kopecks
		Currency:          "980",
		ExternalReference: "invoice-2026-001",
	}
	out, err := cli.PreparePayment(context.Background(), key, payment)
	if monobank.MayHaveBeenDone(err) {
		// Look for the payment first. If it was not found, repeat with the
		// same key: that makes no second payment.
		found, lookErr := cli.PaymentStateByReference(context.Background(), payment.ExternalReference)
		if lookErr == nil {
			fmt.Println("the payment exists:", found.ID, found.State)

			return
		}
		// The first error stays: a refusal of the repeat does not close it.
		first := err
		if out, err = cli.PreparePayment(context.Background(), key, payment); err != nil {
			err = errors.Join(first, err)
		}
	}
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("payment id:", out.ID)
}

func ExampleClient_Statement() {
	cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))

	from := time.Now().Add(-7 * 24 * time.Hour)
	items, err := cli.Statement(context.Background(),
		"UA293220010000026000000000001",
		from, time.Time{}, // empty `to` → "until now"
		business.StatementDown, 100)
	if err != nil {
		log.Fatal(err)
	}
	for _, op := range items {
		fmt.Printf("%s · %s · %s\n",
			time.Unix(op.Time.Unix(), 0).Format(time.RFC3339),
			op.Amount, op.Description)
	}
}
