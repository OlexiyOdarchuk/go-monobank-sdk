package acquiring_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func ExampleNew() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	mer, err := cli.MerchantDetails(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(mer.MerchantID, mer.MerchantName)
}

func ExampleClient_CreateInvoice() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	inv, err := cli.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{
		Amount:   4200, // 42.00 UAH in kopecks
		Currency: 980,
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{
			Reference:   "order-2026-42",
			Destination: "Замовлення №42",
		},
		RedirectURL: "https://yourapp.example.com/done",
		WebHookURL:  "https://yourapp.example.com/invoice-cb",
		PaymentType: acquiring.PaymentDebit,
		Validity:    600, // 10 minutes
	})
	if err != nil {
		log.Fatal(err)
	}
	// Show inv.PageURL to the customer (or 302-redirect).
	fmt.Println(inv.InvoiceID, inv.PageURL)
}

func ExampleClient_FinalizeInvoice() {
	// Hold + finalize is the "auth-then-capture" pattern.
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	// 1. Create with PaymentType: PaymentHold (authorisation only).
	inv, err := cli.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{
		Amount:      10_000,
		Currency:    980,
		PaymentType: acquiring.PaymentHold,
	})
	if err != nil {
		log.Fatal(err)
	}

	// 2. Customer pays; the invoice goes to status "hold".

	// 3. Capture the full held amount. For a part of it use
	// FinalizeInvoicePartial.
	out, err := cli.FinalizeInvoice(context.Background(), &acquiring.FinalizeRequest{
		InvoiceID: inv.InvoiceID,
		Amount:    10_000,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(out.Status)
}

func ExampleClient_FinalizeInvoicePartial() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	// The invoice was created with PaymentHold for 100.00 UAH and is in
	// status "hold". Capture 80.00; the bank releases the remaining 20.00.
	// An amount of 0 returns ErrInvalidAmount and sends nothing.
	out, err := cli.FinalizeInvoicePartial(context.Background(), &acquiring.PartialFinalizeRequest{
		InvoiceID: "p2_9ZgpZVsl3",
		Amount:    8_000,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(out.Status)
}

func ExampleClient_CancelInvoicePartial() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	// Read these IDs from the original refund record. Every attempt
	// uses the same refund ID, even if CancelList has grown.
	const invoiceID, refundID = "p2_4Lq8sXv2mT", "refund-order-42-1"
	ctx := context.Background()
	out, err := cli.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{
		InvoiceID: invoiceID, ExtRef: refundID, Amount: 1_500,
	})
	if err != nil {
		// After a lost answer, reconcile before considering a retry.
		invoice, checkErr := cli.InvoiceStatus(ctx, invoiceID)
		if checkErr != nil {
			log.Print("refund status unavailable")
			return
		}
		for _, op := range invoice.CancelList {
			if op.ExtRef == refundID {
				fmt.Println(op.Status)
				return
			}
		}
		log.Print("refund outcome unknown, check again later")
		return
	}
	fmt.Println(out.Status)
}

func ExampleClient_Statement() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	// Last 24 hours of merchant statement.
	from := time.Now().Add(-24 * time.Hour)
	items, err := cli.Statement(context.Background(), from, time.Time{}, "")
	if err != nil {
		log.Fatal(err)
	}
	for _, op := range items {
		fmt.Printf("%s · %s · %s\n", op.InvoiceID, op.Amount, op.Status)
	}
}

// NewBasket валідовано збирає кошик: обовʼязковий code, total=qty*sum,
// а Build звіряє суму кошика з amount інвойсу.
func ExampleNewBasket() {
	items, err := acquiring.NewBasket().
		AddItem("Кава", "SKU-1", 2, money.UAH(45).Minor, acquiring.WithUnit("шт.")).
		AddItem("Чай", "SKU-2", 1, money.UAH(30).Minor).
		Build(money.UAH(120).Minor) // 2×45 + 1×30 = 120.00
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(items), items[0].Total)
	// Output: 2 9000
}

// ReconcileStatement порівнює виписку банку з локальними записами і
// показує неузгодженості (суми, статуси, відсутні з одного боку).
func ExampleReconcileStatement() {
	stmt := []acquiring.StatementInvoice{
		{InvoiceID: "inv-1", Amount: money.New(14999, currency.UAH), Status: acquiring.StatusSuccess},
	}
	local := map[string]acquiring.LocalPayment{
		"inv-1": {Amount: money.New(9999, currency.UAH)}, // локально інша сума
	}

	rec := acquiring.ReconcileStatement(stmt, local)
	fmt.Println(rec.Clean(), rec.Mismatches[0].Reason)
	// Output: false amount
}

// ClassifyCharge драйвить grace-логіку підписок: невдале списання при
// живому токені — тимчасове (тримати доступ), мертвий токен — ні.
func ExampleClassifyCharge() {
	h := acquiring.ClassifyCharge(acquiring.SubscriptionPaymentFailed, acquiring.WalletCreated)
	fmt.Println(h, h.GraceEligible())
	// Output: charge_failed true
}

func ExampleClient_PollInvoice() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	// Реконсіляційний fallback на випадок втраченого webhook. "expired"
	// приходить webhook-ом лише для холду, який не фіналізували вчасно, і
	// для неоплаченого інвойсу із SaveCardData; для інших неоплачених
	// інвойсів статус треба опитувати.
	inv, err := cli.PollInvoice(context.Background(), "p2_9ZgpZVsl3", acquiring.PollOptions{
		Interval: time.Second,
		Timeout:  2 * time.Minute,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(inv.Status)
}

func ExampleNewWebhookHandler() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	h, err := acquiring.NewWebhookHandler(context.Background(), acquiring.WebhookHandlerOptions{
		Keys:  cli,
		Dedup: acquiring.NewMemoryDeduper(4096), // у проді — persistent
		OnEvent: func(_ context.Context, inv *acquiring.InvoiceStatusResponse) error {
			fmt.Println("invoice", inv.InvoiceID, "→", inv.Status)
			return nil // помилка → 500 → Mono ретраїть
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	// NewWebhookHandler does no network I/O. To fail at startup when the
	// merchant key cannot be fetched, load it now instead of on the
	// first POST.
	if err := h.Warm(context.Background()); err != nil {
		log.Fatal(err)
	}
	http.Handle("/mono/webhook", h)
}

// IsNotFound / IsTooManyRequests класифікують типізовану помилку
// еквайрингу ({errCode, errText}) без розбору рядків.
func ExampleIsNotFound() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	_, err := cli.InvoiceStatus(context.Background(), "does-not-exist")
	switch {
	case acquiring.IsNotFound(err):
		fmt.Println("невідомий invoiceId")
	case acquiring.IsTooManyRequests(err):
		fmt.Println("rate limit — back off")
	case err != nil:
		log.Fatal(err)
	}
}

func ExampleSignMonoPayOrder() {
	// In a real program the key comes from the merchant's PEM file:
	// key, err := acquiring.ParseMonoPayPrivateKey(pemBytes)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}

	// Write the JSON as JSON.stringify does: <, > and & stay as they
	// are, and there is no newline at the end.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(acquiring.CreateInvoiceRequest{
		Amount:   5000, // 50.00 UAH in kopecks
		Currency: currency.UAH,
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{
			Reference:   "order_123456",
			Destination: "Чай & кава <100 г>",
		},
	}); err != nil {
		log.Fatal(err)
	}
	payload := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	order, err := acquiring.SignMonoPayOrder(key, rand.Text(), payload)
	if err != nil {
		log.Fatal(err)
	}

	// Send order as JSON to the page, together with the keyId of
	// Client.MonoPayKeyImport, for window.MonoPay.init.
	fmt.Println(order.PayloadBase64 != "" && order.Signature != "")
	fmt.Println(string(payload))
	// Output:
	// true
	// {"amount":5000,"ccy":980,"merchantPaymInfo":{"reference":"order_123456","destination":"Чай & кава <100 г>"}}
}
