package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

func TestTargets(t *testing.T) {
	got := make(chan string, 4)
	target := func(name string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			got <- name
		}))
		t.Cleanup(srv.Close)

		return srv.URL
	}
	// Every account is listed, so no client-info is read.
	r, err := relay.New(options("fake", "jar", target("budget"), target("tickets")))
	if err != nil {
		t.Fatal(err)
	}
	signer := monobanktest.NewPersonalWebhookSigner(t)
	h, err := webhook.NewHandler(t.Context(), webhook.Options{
		Keys: signer, Relay: r,
		OnEvent: func(context.Context, *webhook.Response) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for id, amount := range map[string]int64{"small": 499_99, "large": 500_00} {
		event := &webhook.Response{Type: "StatementItem"}
		event.Data.AccountID = "jar"
		event.Data.Transaction.ID = id
		event.Data.Transaction.Amount.Minor = amount
		event.Data.Transaction.OperationAmount.Minor = amount
		event.Data.Transaction.Currency = 980
		event.Data.Transaction.Time.Time = time.Now()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, signer.Request(t, "POST", "/webhook", signer.MarshalBody(t, event)))
		if rec.Code != http.StatusOK {
			t.Fatal(id, rec.Code)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	close(got)
	count := map[string]int{}
	for name := range got {
		count[name]++
	}
	if count["budget"] != 2 || count["tickets"] != 1 {
		t.Fatal(count)
	}
}
