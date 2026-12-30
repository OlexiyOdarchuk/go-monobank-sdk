// Package undocopt lets the package of an API tell the root client how to
// notice undocumented behaviour in its answers.
//
// Only the package knows its models and how its errors look, and the root
// client is what sees most of the answers. As with package acquiringopt,
// package monobank installs the function below, so nothing is added to its
// exported API.
package undocopt

import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"

// Package is what the root client needs to know of an API.
type Package struct {
	// Client is the name of the package's client in a report.
	Client undoc.Client
	// Models describes its response types.
	Models *undoc.Registry
	// KnownError reports whether an error body is one of the API: whether
	// its code or its text can be read.
	KnownError func(body []byte) bool
}

// Of gives the place in client, a *monobank.Client, where its Package is
// kept. Package monobank sets it when it is initialized; it is nil while
// the root client does not look at answers.
var Of func(client any) *func() *Package

// Set makes p the Package of client. p is called with the first answer that
// needs it, so a program that makes a client and no call does not pay for
// the models. A client without a Package makes no reports.
func Set(client any, p func() *Package) {
	if Of != nil {
		*Of(client) = p
	}
}
