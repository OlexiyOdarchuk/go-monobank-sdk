package acquiring_test

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func ExampleClient_Receipt() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))
	ctx := context.Background()
	id := os.Getenv("INVOICE_ID")
	receipt, err := cli.Receipt(ctx, id, "") // Leave email empty to avoid sending a copy.
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("PDF available:", receipt.File != "")
	checks, err := cli.FiscalChecks(ctx, id)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Fiscal checks:", len(checks))
}

func ExampleClient_Wallet() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))
	id := os.Getenv("WALLET_ID") // Use the final ID from the bank.
	if id == "" {
		log.Fatal("WALLET_ID is required")
	}
	cards, err := cli.Wallet(context.Background(), id)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Saved cards:", len(cards))
}
