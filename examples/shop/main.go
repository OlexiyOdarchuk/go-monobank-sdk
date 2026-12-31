// Command shop takes one acquiring payment from the invoice to its refund:
// it creates an invoice, receives the webhook of its status, polls when no
// webhook comes, compares its record with the statement, and refunds the
// payment on request. It shows what to do when the outcome of a call is not
// known.
//
// Usage:
//
//	MONO_ACQUIRING_TOKEN=xxx PUBLIC_URL=https://shop.example \
//		go run ./examples/shop
//
// PUBLIC_URL is the https address under which the bank reaches port 8080 of
// this program. Use the test token of https://api.monobank.ua/: no money is
// taken then. Set REFUND=yes to refund the payment at the end.
//
// The order is kept in memory to keep the program short. A shop keeps it in a
// database and writes it there before each call that moves money.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

func main() {
	token, public := os.Getenv("MONO_ACQUIRING_TOKEN"), os.Getenv("PUBLIC_URL")
	if token == "" || public == "" {
		log.Fatal("MONO_ACQUIRING_TOKEN and PUBLIC_URL env vars are required")
	}
	if err := run(acquiring.New(token), public, os.Getenv("REFUND") == "yes"); err != nil {
		log.Fatal(err)
	}
}

func run(cli *acquiring.Client, public string, refund bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	started := time.Now()
	s := &shop{cli: cli, order: order{ID: "42", Amount: money.New(100_00, currency.UAH)}}
	h, err := acquiring.NewWebhookHandler(ctx, acquiring.WebhookHandlerOptions{
		Keys:    cli,
		OnEvent: s.onInvoice,
		OnError: func(err error) { log.Printf("webhook: %v", err) },
		// In production set Dedup, DedupContext or DedupClaim to a store that
		// lasts: the default forgets on a restart.
	})
	if err != nil {
		return err
	}
	if err := h.Warm(ctx); err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/monobank/invoice", h)
	listener, err := net.Listen("tcp", ":8080")
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(listener) }()

	err = s.sell(ctx, public+"/monobank/invoice")
	if err == nil {
		err = s.reconcile(ctx, started)
	}
	if err == nil && refund {
		err = s.refund(ctx)
	}

	stop() // a signal now ends the process at once
	// Let the events in progress finish: 15 s more than the default
	// EventTimeout of 30 s.
	stopCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	stopErr := errors.Join(srv.Shutdown(stopCtx), h.WaitForHandlers(stopCtx))
	if serveErr := <-failed; !errors.Is(serveErr, http.ErrServerClosed) {
		err = errors.Join(err, serveErr)
	}

	return errors.Join(err, stopErr)
}

// order is the shop's own record.
type order struct {
	ID        string
	Amount    money.Money
	InvoiceID string
	Paid      bool
}

type shop struct {
	cli *acquiring.Client

	mu    sync.Mutex
	order order
}

func (s *shop) current() order {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.order
}

// sell creates the invoice and waits until it is paid or closed.
func (s *shop) sell(ctx context.Context, webhookURL string) error {
	o := s.current()
	invoice, err := s.invoice(ctx, o, webhookURL)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.order.InvoiceID = invoice.InvoiceID
	s.mu.Unlock()
	fmt.Println("Pay here:", invoice.PageURL)

	// A webhook may be lost, and most invoices that expire send none, so the
	// status is polled too. The two agree on the order in paid.
	status, err := s.cli.PollInvoice(ctx, invoice.InvoiceID, acquiring.PollOptions{
		Interval: 3 * time.Second, Timeout: 11 * time.Minute,
	})
	if err != nil {
		return fmt.Errorf("the status of the invoice is not known yet: %w", err)
	}
	if err := s.onInvoice(ctx, status); err != nil {
		return err
	}
	if !s.current().Paid {
		return fmt.Errorf("the invoice was not paid: %s", status.Status)
	}

	return nil
}

// invoice makes two attempts, each with a Reference of its own.
func (s *shop) invoice(ctx context.Context, o order, webhookURL string) (*acquiring.CreateInvoiceResponse, error) {
	var lost error
	for attempt := range 2 {
		// Store the reference with the order before the call.
		made, err := s.cli.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{
			Amount: o.Amount.Minor, Currency: o.Amount.Code,
			MerchantPaymInfo: &acquiring.MerchantPaymInfo{
				Reference:   fmt.Sprintf("order-%s-%d", o.ID, attempt+1),
				Destination: "Order " + o.ID,
			},
			WebHookURL: webhookURL, PaymentType: acquiring.PaymentDebit, Validity: 600,
		})
		switch {
		case err == nil:
			return made, nil
		case monobank.NotSent(err):
			// Nothing reached the bank.
		case monobank.MayHaveBeenDone(err):
			// The invoice may exist, but nobody has its page, so nobody can pay
			// it and another one is safe. That is so only for an ordinary
			// invoice: PaymentDirect, WalletPayment and SyncPayment charge at
			// once, and a QR cash desk shows the invoice to the buyer.
		default:
			return nil, err // refused: a repeat would be refused too
		}
		lost = err
	}

	return nil, lost
}

// onInvoice records a status, from a webhook or from polling. It may get the
// same status twice, and an older one after a newer one.
func (s *shop) onInvoice(_ context.Context, invoice *acquiring.InvoiceStatusResponse) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The ID comes from CreateInvoice. An equal reference is not enough. The
	// webhook can be faster than the answer of CreateInvoice: an error then
	// makes the bank deliver it again.
	if invoice.InvoiceID != s.order.InvoiceID {
		return errors.New("an invoice that the shop does not know")
	}
	if invoice.Status != acquiring.InvoiceSuccess || s.order.Paid {
		return nil
	}
	if !invoice.Amount.Equal(s.order.Amount) {
		log.Print("the amount is not that of the order, a person has to look at it")

		return nil
	}
	s.order.Paid = true
	fmt.Println("Order", s.order.ID, "is paid.")

	return nil
}

// reconcile compares the shop's record with the bank's statement. A shop does
// it once a day for all orders.
func (s *shop) reconcile(ctx context.Context, from time.Time) error {
	// Without the rows that could not be read the result would be wrong, so an
	// error ends it.
	statement, err := s.cli.Statement(ctx, from.Add(-time.Minute), time.Time{}, "")
	if err != nil {
		return err
	}
	o := s.current()
	result := acquiring.ReconcileStatement(statement, map[string]acquiring.LocalPayment{
		o.InvoiceID: {Amount: o.Amount, Status: acquiring.StatusSuccess},
	})
	for _, m := range result.Mismatches {
		fmt.Println("Look at invoice", m.InvoiceID, "because of its", m.Reason)
	}
	for _, id := range result.OnlyLocal {
		fmt.Println("Not in the statement yet, read its status:", id)
	}
	for _, row := range result.OnlyRemote {
		fmt.Println("The shop has no record of invoice", row.InvoiceID)
	}
	if result.Clean() {
		fmt.Println("The statement agrees with the order.")
	}

	return nil
}

// refund returns the whole payment with one request. A shop that tries again
// follows ExampleClient_CancelInvoicePartial of the acquiring package.
func (s *shop) refund(ctx context.Context) error {
	o := s.current()
	// Store the ExtRef with your ID of the refund before the call. The bank
	// documents no deduplication by it: a second request can refund twice.
	extRef := "refund-" + o.ID + "-1"
	made, err := s.cli.CancelInvoice(ctx, &acquiring.CancelRequest{InvoiceID: o.InvoiceID, ExtRef: extRef})
	if err == nil {
		// Processing means accepted and not finished, failure comes here too.
		fmt.Println("Refund:", made.Status)

		return nil
	}
	if !monobank.MayHaveBeenDone(err) {
		return err // refused, or it did not reach the bank: nothing was refunded
	}

	// The answer was lost. Look for the refund, and do not send another.
	invoice, readErr := s.cli.InvoiceStatus(ctx, o.InvoiceID)
	if readErr == nil {
		for _, op := range invoice.CancelList {
			if op.ExtRef == extRef {
				fmt.Println("Refund:", op.Status)

				return nil
			}
		}
	}

	// It may not be listed yet. Look again later; if it stays unknown, a person
	// checks it in the merchant cabinet.
	return errors.Join(fmt.Errorf("it is not known whether the refund was made: %w", err), readErr)
}
