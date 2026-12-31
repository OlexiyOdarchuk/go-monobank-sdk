package relay_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/mcc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook/relay"
)

func ExampleFilter() {
	// Hryvnia donations of at least 100 UAH into one jar.
	minAmount := int64(100_00)
	jar := relay.Filter{
		Accounts:      []string{"jar-id"},
		Direction:     relay.Credit,
		MinAmount:     &minAmount,
		CurrencyCodes: []currency.Code{currency.UAH},
	}
	if err := jar.Validate(); err != nil {
		fmt.Println(err)
		return
	}

	// Spending in shops and cafés, as JSON.
	food := relay.Filter{
		Direction:  relay.Debit,
		Categories: []mcc.Category{mcc.CategoryGroceries, mcc.CategoryRestaurants},
		MCC:        []relay.MCCRange{{From: 5411, To: 5411}, {From: 5811, To: 5814}},
	}
	b, err := json.Marshal(food)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(string(b))
	// Output:
	// {"direction":"debit","mcc":[5411,[5811,5814]],"categories":["Groceries","Restaurants"]}
}

func ExampleFilter_UnmarshalJSON() {
	var f relay.Filter
	err := json.Unmarshal([]byte(`{"directon":"credit"}`), &f)
	fmt.Println(err)

	err = json.Unmarshal([]byte(`{"hold":false,"hold":true}`), &f)
	fmt.Println(err)

	err = json.Unmarshal([]byte(`{"mcc":[5411,[5811,5814]],"hold":false}`), &f)
	fmt.Println(err, len(f.MCC), *f.Hold)
	// Output:
	// relay: bad filter: unknown field "directon"
	// relay: bad filter: the filter has a key more than once
	// <nil> 2 false
}

func ExampleNew() {
	ctx := context.Background()
	minDonation := int64(100_00)
	r, err := relay.New(relay.Options{
		// Only events of the owner's own accounts and jars. A client of
		// its own: it shares the token's client-info limit, not a limiter.
		Owner: personal.New(os.Getenv("MONO_TOKEN")),
		Targets: []relay.Target{
			// Money in, to the budget app.
			{URL: "https://budget.example/mono/hook-secret", Filter: relay.Filter{Direction: relay.Credit}},
			// Donations of 100 UAH or more to the charity event's jar, to the
			// program that sends a ticket for each.
			{
				URL:           "http://tickets:8080/hook",
				AllowInsecure: true, // a container network
				Filter: relay.Filter{
					Accounts:  []string{os.Getenv("EVENT_JAR_ID")},
					Direction: relay.Credit,
					MinAmount: &minDonation,
				},
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	h, err := webhook.NewHandler(ctx, webhook.Options{
		Keys:    bank.New(),
		Dedup:   webhook.NewMemoryDeduper(10_000),
		Relay:   r,
		OnEvent: func(context.Context, *webhook.Response) error { return nil },
	})
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Addr: ":8443", Handler: h, ReadHeaderTimeout: 5 * time.Second}
	stopping, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		// ListenAndServe always returns an error; after Shutdown it is
		// ErrServerClosed, which is not a failure.
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-stopping.Done()
	stop() // a second signal ends the process at once

	// The relay first (the bank gets 503 and delivers again later), then the
	// server, which waits for OnEvent: give it 10 s more than the
	// default EventTimeout of 30 s. The grace period of a container has to be longer
	// than the sum, 50 s here. The defaults are too short: Docker gives 10 s
	// (docker stop --timeout, stop_grace_period), Kubernetes 30 s
	// (terminationGracePeriodSeconds).
	relayCtx, cancelRelay := context.WithTimeout(ctx, 10*time.Second)
	defer cancelRelay()
	if err := r.Shutdown(relayCtx); err != nil {
		log.Print(err)
	}
	srvCtx, cancelSrv := context.WithTimeout(ctx, 40*time.Second)
	defer cancelSrv()
	if err := srv.Shutdown(srvCtx); err != nil {
		log.Print(err)
	}
	// Over HTTP/2 Shutdown does not wait for all of them.
	if err := h.WaitForHandlers(srvCtx); err != nil {
		log.Print(err)
	}
}
