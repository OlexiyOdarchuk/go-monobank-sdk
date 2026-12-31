// Command acquiring demonstrates the acquiring (merchant) API:
// create an invoice for 1.00 UAH, print its checkout URL, then poll
// until the invoice is paid, cancelled or expires.
//
// Usage:
//
//	MONO_ACQUIRING_TOKEN=xxx go run ./examples/acquiring
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func sanitizeLogValue(s string) string {
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

func main() {
	token := os.Getenv("MONO_ACQUIRING_TOKEN")
	if token == "" {
		log.Fatal("MONO_ACQUIRING_TOKEN env var is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cli := acquiring.New(token)

	// Sanity check: merchant we're authed as.
	mer, err := cli.MerchantDetails(ctx)
	if err != nil {
		log.Fatalf("MerchantDetails: %s", sanitizeLogValue(err.Error()))
	}
	fmt.Printf("Merchant: %s (EDRPOU %s)\n", mer.MerchantName, mer.EDRPOU)

	// Create a 1.00 UAH invoice (100 kopecks).
	reference := fmt.Sprintf("demo-%d", time.Now().Unix()) // new for every payment attempt
	inv, err := cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
		Amount:   100,
		Currency: 980,
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{
			Reference:   reference,
			Destination: "go-monobank-sdk example invoice",
		},
		Validity:    600, // 10 minutes
		PaymentType: acquiring.PaymentDebit,
	})
	if monobank.MayHaveBeenDone(err) {
		// The invoice may exist, but nobody has got its page, so a new one with
		// a new reference is safe. For a charge (PaymentDirect, WalletPayment,
		// SyncPayment) or a QR cash desk look for the payment first.
		log.Fatalf("CreateInvoice: the outcome is unknown, look for the reference %s in Statement: %s",
			reference, sanitizeLogValue(err.Error()))
	}
	if err != nil {
		log.Fatalf("CreateInvoice: %s", sanitizeLogValue(err.Error()))
	}
	fmt.Printf("Invoice %s\n  Checkout: %s\n", inv.InvoiceID, inv.PageURL)

	// Poll status until terminal.
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Fatalf("waiting: %s", sanitizeLogValue(ctx.Err().Error()))
		case <-tick.C:
		}

		st, err := cli.InvoiceStatus(ctx, inv.InvoiceID)
		if err != nil {
			log.Fatalf("InvoiceStatus: %s", sanitizeLogValue(err.Error()))
		}
		fmt.Printf("  status=%s amount=%s finalAmount=%s\n",
			st.Status, st.Amount, st.FinalAmount)

		// These statuses end the polling. Before charging again for the
		// order, a shop follows "Unknown outcomes" in the package
		// documentation of acquiring.
		switch st.Status {
		case acquiring.InvoiceSuccess, acquiring.InvoiceFailure,
			acquiring.InvoiceReversed, acquiring.InvoiceExpired:
			return
		}
	}
}
