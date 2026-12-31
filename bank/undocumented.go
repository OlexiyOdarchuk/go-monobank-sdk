package bank

import (
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// init installs the accessor for the webhook handlers: package undocopt
// cannot import this one.
func init() { //nolint:gochecknoinits // see above
	undocopt.BankKeys = func(keys any) (undoc.Options, bool) {
		c, ok := keys.(*Client)
		if !ok || c == nil {
			return 0, false
		}

		return undocopt.Changed(&c.c, "https://api.monobank.ua"), true
	}
}
