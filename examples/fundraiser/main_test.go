package main

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

func TestProgress(t *testing.T) {
	for want, info := range map[string]jar.Info{
		"Raised 100.00 UAH of 250.50 UAH, 150.50 UAH to go.":    {Amount: 100_00, Goal: 250_50, Currency: 980},
		"Raised 250.50 UAH, the goal of 250.50 UAH is reached.": {Amount: 250_50, Goal: 250_50, Currency: 980},
		"Raised 100.00 UAH.": {Amount: 100_00, Currency: 980},
		"The jar is closed.": {Amount: 100_00, Goal: 250_50, Currency: 980, Closed: true},
	} {
		if got := progress(&info); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
