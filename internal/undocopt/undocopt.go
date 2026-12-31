// Package undocopt lets the package of an API tell the root client how to
// notice undocumented behaviour in its answers.
//
// Only the package knows its models and how its errors look, and the root
// client is what sees most of the answers. As with package acquiringopt,
// package monobank installs the functions below, so that nothing is added to
// its exported API.
//
// The webhook receivers ask here whether their keys come from the SDK's own
// client; packages monobank and bank install the functions for that.
package undocopt

import (
	"reflect"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// Package is what the root client needs to know of an API.
type Package struct {
	// Client is the name of the package's client in a report.
	Client undoc.Client
	// BaseURL is the one its client has by itself. Only the root client reads it.
	BaseURL string
	// Models describes its types.
	Models *undoc.Registry
	// Requests are the types of the JSON bodies it sends, by endpoint as a
	// report names it, such as "POST /personal/payment/create".
	Requests map[string]reflect.Type
	// KnownError reports whether an error body is one of the API: whether
	// its code or its text can be read. When nil, the root client says so.
	KnownError func(body []byte) bool
}

// Of gives the place in client, a *monobank.Client, where its Package is
// kept. Package monobank sets it when it is initialized.
var Of func(client any) *func() *Package

// Install makes p the Package of client. p is called with the first answer that
// needs it, so a program that makes a client and no call does not pay for
// the models. A client without a Package makes no reports.
func Install(client any, p func() *Package) { *Of(client) = p }

// SetBaseURL gives client, a *monobank.Client, the base URL of its package's
// API, which is not one that the application chose. Package monobank sets it
// when it is initialized.
var SetBaseURL func(client any, uri string)

// Changed gives which of the base URL and the HTTP client of client, a
// *monobank.Client, are not those it would have by itself; baseURL is that of
// its API. Package monobank sets it when it is initialized.
var Changed func(client any, baseURL string) undoc.Options

// BankKeys gives Changed for keys when that is package bank's own client, the
// one the bank's key can come from without the application in between.
// Package bank sets it when it is initialized.
var BankKeys func(keys any) (changed undoc.Options, ok bool)

// BankModels describes the types of package bank, which several APIs answer
// with, in r. Package bank sets it when it is initialized.
var BankModels func(r *undoc.Registry)

// Via is what a receiver whose keys are the bank's reports with.
func Via(keys any) undoc.Via {
	if BankKeys == nil {
		return undoc.Via{}
	}
	changed, ok := BankKeys(keys)

	return undoc.Via{Options: changed, KeysFromBank: ok}
}
