package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

const paid = `{"invoiceId":"inv-1","status":"success","amount":10000,"ccy":980`

func newShop(t *testing.T) (*shop, *monobanktest.Server) {
	bank := monobanktest.NewServer(t)
	cli := acquiring.New("fake", bank.Option())
	t.Cleanup(func() { _ = cli.Close() })

	return &shop{cli: cli, order: order{ID: "42", Amount: money.New(100_00, currency.UAH)}}, bank
}

func TestSellAfterALostAnswer(t *testing.T) {
	s, bank := newShop(t)
	bank.Handle("POST", "/api/merchant/invoice/create", monobanktest.Sequence(
		monobanktest.Error(http.StatusBadGateway, "bad gateway"),
		monobanktest.JSON(`{"invoiceId":"inv-1","pageUrl":"https://pay.example/inv-1"}`)))
	bank.Handle("GET", "/api/merchant/invoice/status", monobanktest.JSON(paid+`}`))
	bank.HandlePrefix("GET", "/api/merchant/statement", monobanktest.JSON(`{"list":[`+paid+`,"date":"2026-12-31T10:00:00Z"}]}`))
	if err := s.sell(t.Context(), "https://shop.example/monobank/invoice"); err != nil {
		t.Fatal(err)
	}
	if o := s.current(); !o.Paid || o.InvoiceID != "inv-1" {
		t.Fatal(o)
	}
	if err := s.reconcile(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestSellRefused(t *testing.T) {
	s, bank := newShop(t)
	bank.Handle("POST", "/api/merchant/invoice/create", monobanktest.ErrorWithCode(http.StatusBadRequest, "BAD_REQUEST", "no"))
	if err := s.sell(t.Context(), "https://shop.example/monobank/invoice"); !acquiring.IsBadRequest(err) {
		t.Fatal(err)
	}
}

func TestAnotherAmountIsNotAPayment(t *testing.T) {
	s, _ := newShop(t)
	s.order.InvoiceID = "inv-1"
	less := &acquiring.InvoiceStatusResponse{InvoiceID: "inv-1", Status: acquiring.InvoiceSuccess, Amount: money.UAH(1)}
	if err := s.onInvoice(t.Context(), less); err != nil || s.current().Paid {
		t.Fatal(err, s.current())
	}
	less.InvoiceID = "inv-2"
	if err := s.onInvoice(t.Context(), less); err == nil {
		t.Fatal("an unknown invoice was accepted")
	}
}

func TestRefundWithALostAnswer(t *testing.T) {
	s, bank := newShop(t)
	s.order.InvoiceID, s.order.Paid = "inv-1", true
	calls := 0
	bank.Handle("POST", "/api/merchant/invoice/cancel", monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	}))
	bank.Handle("GET", "/api/merchant/invoice/status", monobanktest.Sequence(
		monobanktest.JSON(paid+`,"cancelList":[{"status":"success","amount":10000,"ccy":980,"extRef":"refund-42-1"}]}`),
		monobanktest.JSON(paid+`}`)))
	if err := s.refund(t.Context()); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	err := s.refund(t.Context())
	if !monobank.MayHaveBeenDone(err) || !strings.Contains(err.Error(), "not known") || calls != 2 {
		t.Fatal(err, calls)
	}
}
