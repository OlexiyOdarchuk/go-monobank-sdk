package site_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// region: invoice
// createInvoice makes the page where the buyer pays for an order. Store the
// reference before the call and the invoice id after it, both with the order.
func createInvoice(ctx context.Context, shop *acquiring.Client, reference string, total money.Money) (*acquiring.CreateInvoiceResponse, error) {
	return shop.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
		Amount:   total.Minor,
		Currency: total.Code,
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{
			Reference:   reference, // new for every attempt: "order-42-1"
			Destination: "Order 42",
		},
		RedirectURL: "https://shop.example/thanks",
		WebHookURL:  "https://shop.example/webhooks/monobank/acquiring/a-long-random-part",
		Validity:    3600, // seconds; 24 hours without it
	})
}

// endregion

// region: order
// Order is what the shop keeps for one invoice.
type Order struct {
	InvoiceID string
	Total     money.Money
	Status    acquiring.InvoiceStatus
	Modified  time.Time // when the bank last changed the invoice
}

// apply takes a state of the invoice, from the webhook or from InvoiceStatus.
func (o *Order) apply(inv *acquiring.InvoiceStatusResponse) error {
	if inv.InvoiceID != o.InvoiceID || inv.Amount != o.Total {
		return errors.New("this invoice is not of this order")
	}
	modified, err := time.Parse(time.RFC3339, inv.ModifiedDate)
	if err != nil {
		return err
	}
	if modified.Before(o.Modified) {
		return nil // an older event that came later
	}
	switch inv.Status {
	case acquiring.InvoiceCreated, acquiring.InvoiceProcessing, acquiring.InvoiceHold:
		if o.Status == acquiring.InvoiceSuccess {
			return nil // the times have seconds only: a paid invoice does not go back
		}
	}
	o.Status, o.Modified = inv.Status, modified
	return nil
}

// Paid tells whether to send the goods.
func (o *Order) Paid() bool { return o.Status == acquiring.InvoiceSuccess }

// endregion

// region: webhook
// newInvoiceHandler receives the bank's messages about invoices. save finds
// the order by inv.InvoiceID, applies the state and stores it.
func newInvoiceHandler(ctx context.Context, shop *acquiring.Client,
	save func(ctx context.Context, inv *acquiring.InvoiceStatusResponse) error, report func(error),
) (*acquiring.WebhookHandler, error) {
	h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
		Keys:    shop, // the client reads the merchant's key
		OnEvent: save, // an error here is answered 500, and the bank tries again
		OnError: report,
	})
	if err != nil {
		return nil, err
	}
	return h, h.Warm(ctx) // read the key now, so a wrong token shows at the start
}

// endregion

// region: poll
// waitForInvoice asks for the status until the invoice is paid, failed or
// expired, for two minutes at most.
func waitForInvoice(ctx context.Context, shop *acquiring.Client, invoiceID string) (*acquiring.InvoiceStatusResponse, error) {
	inv, err := shop.PollInvoice(ctx, invoiceID, acquiring.PollOptions{
		Interval: 3 * time.Second,
		Timeout:  2 * time.Minute,
	})
	if errors.Is(err, acquiring.ErrPollTimeout) && inv != nil {
		return inv, nil // not paid yet: ask again later
	}
	return inv, err
}

// endregion

// region: refund
// refund returns a part of a paid invoice. Store extRef before the call: a new
// one for every attempt.
func refund(ctx context.Context, shop *acquiring.Client, invoiceID, extRef string, part money.Money) error {
	answer, err := shop.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{
		InvoiceID: invoiceID,
		ExtRef:    extRef,
		Amount:    part.Minor,
	})
	if monobank.MayHaveBeenDone(err) {
		// Do not send it again. Look for extRef in CancelList of InvoiceStatus.
		return fmt.Errorf("refund %s: the outcome is unknown: %w", extRef, err)
	}
	if err != nil {
		return err // the bank refused this attempt
	}
	if answer.Status == acquiring.StatusFailure {
		return fmt.Errorf("refund %s failed", extRef)
	}
	return nil // success, or processing: the money is on its way
}

// endregion

// region: hold
// capture takes a part of the held money; the bank releases the rest. The
// invoice was created with PaymentType: acquiring.PaymentHold.
func capture(ctx context.Context, shop *acquiring.Client, invoiceID string, part money.Money) error {
	inv, err := shop.InvoiceStatus(ctx, invoiceID)
	if err != nil {
		return err
	}
	if inv.Status != acquiring.InvoiceHold {
		return fmt.Errorf("nothing is held: the invoice is %s", inv.Status)
	}
	_, err = shop.FinalizeInvoicePartial(ctx, &acquiring.PartialFinalizeRequest{
		InvoiceID: invoiceID,
		Amount:    part.Minor,
	})
	return err // nil: the request was accepted; the webhook brings the result
}

// release gives all the held money back to the buyer. After capture the same
// call would be a refund, so it asks for the status first.
func release(ctx context.Context, shop *acquiring.Client, invoiceID, extRef string) error {
	inv, err := shop.InvoiceStatus(ctx, invoiceID)
	if err != nil {
		return err
	}
	if inv.Status != acquiring.InvoiceHold {
		return fmt.Errorf("nothing is held: the invoice is %s", inv.Status)
	}
	_, err = shop.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: invoiceID, ExtRef: extRef})
	return err
}

// endregion

// region: receipt
// receiptPDF returns the receipt of a paid invoice. With an empty email the
// bank sends no letter.
func receiptPDF(ctx context.Context, shop *acquiring.Client, invoiceID string) ([]byte, error) {
	receipt, err := shop.Receipt(ctx, invoiceID, "")
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(receipt.File)
}

// fiscalLinks returns the pages of the fiscal checks that are ready.
func fiscalLinks(ctx context.Context, shop *acquiring.Client, invoiceID string) ([]string, error) {
	checks, err := shop.FiscalChecks(ctx, invoiceID)
	if err != nil {
		return nil, err
	}
	var links []string
	for _, check := range checks {
		if check.Status == acquiring.FiscalDone && check.TaxURL != "" {
			links = append(links, check.TaxURL)
		}
	}
	return links, nil
}

// endregion

// region: reconcile
// reconcile compares the payments of a period in the bank with the shop's own,
// by invoice id.
func reconcile(ctx context.Context, shop *acquiring.Client, from, to time.Time, orders map[string]acquiring.LocalPayment) (*acquiring.Reconciliation, error) {
	rows, err := shop.Statement(ctx, from, to, "")
	if err != nil {
		return nil, err // also when a row could not be read: the list is not complete
	}
	return acquiring.ReconcileStatement(rows, orders), nil
}

// endregion

// region: save-card
// createInvoiceAndSaveCard asks the bank to keep the card, if the buyer agreed.
func createInvoiceAndSaveCard(ctx context.Context, shop *acquiring.Client, reference, walletID string, total money.Money) (*acquiring.CreateInvoiceResponse, error) {
	return shop.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
		Amount:           total.Minor,
		Currency:         total.Code,
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{Reference: reference},
		SaveCardData:     &acquiring.SaveCardData{SaveCard: true, WalletID: walletID},
	})
}

// savedWallet returns the wallet id to store with the buyer, or "" while the
// bank has not saved the card yet.
func savedWallet(inv *acquiring.InvoiceStatusResponse) string {
	if inv.WalletData == nil || inv.WalletData.Status != acquiring.WalletCreated {
		return ""
	}
	return inv.WalletData.WalletID // may differ from the one you sent
}

// endregion

// region: pay-saved
// payWithSavedCard charges the first saved card while the buyer is on the site.
func payWithSavedCard(ctx context.Context, shop *acquiring.Client, walletID, reference string, total money.Money) (*acquiring.WalletPaymentResponse, error) {
	cards, err := shop.Wallet(ctx, walletID)
	if err != nil {
		return nil, err
	}
	if len(cards) == 0 {
		return nil, errors.New("no saved cards")
	}
	return shop.WalletPayment(ctx, &acquiring.WalletPaymentRequest{
		CardToken:        cards[0].CardToken,
		Amount:           total.Minor,
		Currency:         total.Code,
		InitiationKind:   acquiring.InitClient, // the buyer pressed the button
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{Reference: reference},
		RedirectURL:      "https://shop.example/thanks", // after 3-D Secure
	})
}

// endregion

// region: test-mode
// newTestShop makes a client for the test token from https://api.monobank.ua/.
func newTestShop(testToken string, opts ...monobank.Option) *acquiring.Client {
	return acquiring.New(testToken, append(opts, acquiring.WithMode(acquiring.ModeTest))...)
}

// endregion

var total = money.New(42_00, currency.UAH)

const invoiceStatus = `{"invoiceId":"inv-1","status":"%s","amount":4200,"ccy":980,"modifiedDate":"%s"}`

func TestInvoice(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	s := monobanktest.NewServer(t).WithAcquiringPubKey(signer)
	s.Handle("POST", "/api/merchant/invoice/create", monobanktest.JSON(
		`{"invoiceId":"inv-1","pageUrl":"https://pay.example/inv-1"}`))
	shop := newTestShop("fake", s.Option())
	defer shop.Close()
	inv, err := createInvoice(t.Context(), shop, "order-42-1", total)
	if err != nil {
		t.Fatal(err)
	}
	order := &Order{InvoiceID: inv.InvoiceID, Total: total}
	h, err := newInvoiceHandler(t.Context(), shop, func(_ context.Context, inv *acquiring.InvoiceStatusResponse) error {
		return order.apply(inv)
	}, func(err error) { t.Log(err) })
	if err != nil {
		t.Fatal(err)
	}
	send := func(status, modified string) int {
		return deliver(h, signer.Request(t, "POST", "/hook", fmt.Appendf(nil, invoiceStatus, status, modified)))
	}
	if code := send("success", "2026-12-01T10:05:00Z"); code != 200 || !order.Paid() {
		t.Fatal(code, order)
	}
	// An event that the bank made earlier does not undo the payment.
	if code := send("processing", "2026-12-01T10:04:00Z"); code != 200 || !order.Paid() {
		t.Fatal(code, order)
	}
	order.Total = money.New(43_00, currency.UAH)
	if err := order.apply(&acquiring.InvoiceStatusResponse{InvoiceID: "inv-1", Amount: total}); err == nil {
		t.Fatal("another amount was taken for the payment")
	}
	if _, err := shop.Receipt(t.Context(), "inv-1", ""); !errors.Is(err, acquiring.ErrTestMode) {
		t.Fatal(err)
	}
}

func TestAfterPayment(t *testing.T) {
	s := monobanktest.NewServer(t)
	shop := acquiring.New("fake", s.Option())
	defer shop.Close()
	s.Handle("GET", "/api/merchant/invoice/status", monobanktest.JSON(fmt.Sprintf(invoiceStatus, "hold", "2026-12-01T10:05:00Z")))
	s.Handle("POST", "/api/merchant/invoice/finalize", monobanktest.JSON(`{"status":"success"}`))
	if err := capture(t.Context(), shop, "inv-1", money.New(40_00, currency.UAH)); err != nil {
		t.Fatal(err)
	}
	s.Handle("GET", "/api/merchant/invoice/status", monobanktest.JSON(fmt.Sprintf(invoiceStatus, "success", "2026-12-01T10:05:00Z")))
	if err := capture(t.Context(), shop, "inv-1", total); err == nil {
		t.Fatal("captured an invoice that is not held")
	}
	if inv, err := waitForInvoice(t.Context(), shop, "inv-1"); err != nil || inv.Status != acquiring.InvoiceSuccess {
		t.Fatal(inv, err)
	}

	s.Handle("POST", "/api/merchant/invoice/cancel", monobanktest.Sequence(
		monobanktest.JSON(`{"status":"processing","createdDate":"x","modifiedDate":"x"}`),
		monobanktest.JSON(`{"status":"failure","createdDate":"x","modifiedDate":"x"}`),
		monobanktest.ErrorWithCode(400, "WRONG_CANCEL_AMOUNT", "wrong amount"),
		monobanktest.Error(502, "bad gateway")))
	part := money.New(10_00, currency.UAH)
	if err := refund(t.Context(), shop, "inv-1", "r-1", part); err != nil {
		t.Fatal(err)
	}
	for _, unknown := range []bool{false, false, true} {
		if err := refund(t.Context(), shop, "inv-1", "r-2", part); err == nil || monobank.MayHaveBeenDone(err) != unknown {
			t.Fatal(unknown, err)
		}
	}
	s.Handle("POST", "/api/merchant/invoice/cancel", monobanktest.JSON(`{"status":"success","createdDate":"x","modifiedDate":"x"}`))
	if err := release(t.Context(), shop, "inv-1", "r-3"); err == nil {
		t.Fatal("released an invoice that is not held")
	}
	s.Handle("GET", "/api/merchant/invoice/status", monobanktest.JSON(fmt.Sprintf(invoiceStatus, "hold", "2026-12-01T10:05:00Z")))
	if err := release(t.Context(), shop, "inv-1", "r-3"); err != nil {
		t.Fatal(err)
	}

	s.Handle("GET", "/api/merchant/invoice/receipt", monobanktest.JSON(`{"file":"JVBERg=="}`))
	if pdf, err := receiptPDF(t.Context(), shop, "inv-1"); err != nil || string(pdf) != "%PDF" {
		t.Fatal(string(pdf), err)
	}
	s.Handle("GET", "/api/merchant/invoice/fiscal-checks", monobanktest.JSON(
		`{"checks":[{"id":"1","type":"sale","status":"done","taxUrl":"https://tax.example/1","fiscalizationSource":"checkbox"},
		{"id":"2","type":"sale","status":"process","fiscalizationSource":"checkbox"}]}`))
	if links, err := fiscalLinks(t.Context(), shop, "inv-1"); err != nil || len(links) != 1 {
		t.Fatal(links, err)
	}

	s.Handle("GET", "/api/merchant/statement", monobanktest.JSON(
		`{"list":[{"invoiceId":"inv-1","status":"success","amount":4200,"ccy":980,"date":"2026-12-01T10:05:00Z"}]}`))
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	result, err := reconcile(t.Context(), shop, day, day.AddDate(0, 0, 1), map[string]acquiring.LocalPayment{
		"inv-1": {Amount: total, Status: acquiring.StatusSuccess},
		"inv-2": {Amount: total, Status: acquiring.StatusSuccess},
	})
	if err != nil || len(result.OnlyLocal) != 1 || len(result.OnlyRemote)+len(result.Mismatches) != 0 {
		t.Fatal(result, err)
	}
}

func TestSavedCard(t *testing.T) {
	s := monobanktest.NewServer(t)
	shop := acquiring.New("fake", s.Option())
	defer shop.Close()
	s.Handle("POST", "/api/merchant/invoice/create", monobanktest.JSON(`{"invoiceId":"inv-1","pageUrl":"https://pay.example/inv-1"}`))
	if _, err := createInvoiceAndSaveCard(t.Context(), shop, "order-42-1", "w-mine", total); err != nil {
		t.Fatal(err)
	}
	inv := &acquiring.InvoiceStatusResponse{WalletData: &acquiring.WalletData{WalletID: "w-mine", Status: acquiring.WalletNew}}
	if id := savedWallet(inv); id != "" {
		t.Fatal(id)
	}
	inv.WalletData = &acquiring.WalletData{WalletID: "w-bank", Status: acquiring.WalletCreated}
	if id := savedWallet(inv); id != "w-bank" {
		t.Fatal(id)
	}
	s.Handle("GET", "/api/merchant/wallet", monobanktest.JSON(`{"wallet":[{"cardToken":"card","maskedPan":"444403******1902"}]}`))
	s.Handle("POST", "/api/merchant/wallet/payment", monobanktest.JSON(
		`{"invoiceId":"inv-2","status":"success","amount":4200,"ccy":980,"createdDate":"x","modifiedDate":"x"}`))
	if paid, err := payWithSavedCard(t.Context(), shop, "w-bank", "order-43-1", total); err != nil || paid.InvoiceID != "inv-2" {
		t.Fatal(paid, err)
	}
}

func TestOrderDoesNotGoBack(t *testing.T) {
	const at = "2026-12-01T10:05:00Z"
	total := money.New(42_00, currency.UAH)
	order := Order{InvoiceID: "inv-1", Total: total}
	for _, step := range []struct {
		status acquiring.InvoiceStatus
		paid   bool
	}{
		{acquiring.InvoiceProcessing, false},
		{acquiring.InvoiceSuccess, true},
		{acquiring.InvoiceProcessing, true}, // came late, with the same time
		{acquiring.InvoiceReversed, false},
	} {
		err := order.apply(&acquiring.InvoiceStatusResponse{
			InvoiceID: "inv-1", Status: step.status, Amount: total, ModifiedDate: at,
		})
		if err != nil || order.Paid() != step.paid {
			t.Fatal(step, order.Status, err)
		}
	}
}
