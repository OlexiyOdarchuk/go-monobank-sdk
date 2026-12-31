package site_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// region: convert
// inHryvnias converts an amount at the bank's rate, without a float.
func inHryvnias(rates bank.Rates, price money.Money) (money.Money, error) {
	return rates.Convert(price, currency.UAH)
}

// endregion

// region: cache
// RateCache asks the bank for the rates at most once in five minutes.
type RateCache struct {
	Client *bank.Client

	mu     sync.Mutex
	rates  bank.Rates
	loaded time.Time
}

func (c *RateCache) Rates(ctx context.Context) (bank.Rates, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rates != nil && time.Since(c.loaded) < 5*time.Minute {
		return c.rates, nil
	}
	rates, err := c.Client.Rates(ctx)
	if err != nil {
		return nil, err
	}
	c.rates, c.loaded = rates, time.Now()
	return rates, nil
}

// endregion

func TestRates(t *testing.T) {
	calls := 0
	s := monobanktest.NewServer(t).WithRates(bank.Rates{
		{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 41.5, RateSell: 42},
	})
	client := bank.New(s.Option(), countRequests(&calls))
	defer client.Close()
	cache := &RateCache{Client: client}
	for range 2 {
		rates, err := cache.Rates(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got, err := inHryvnias(rates, money.New(100_00, currency.USD))
		if err != nil || got != money.New(4150_00, currency.UAH) {
			t.Fatal(got, err)
		}
	}
	if calls != 1 {
		t.Fatalf("%d requests, want 1", calls)
	}
}
