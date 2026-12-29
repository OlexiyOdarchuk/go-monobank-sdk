// Package useragent has the User-Agent that every client of the SDK
// sends: the shared one and those of installment and jar, which do not
// import the root package.
package useragent

import (
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
)

const modulePath = "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"

// develVersion is used when the build does not have the SDK as a
// dependency: in the SDK's own tests and examples, or without build info.
const develVersion = "(devel)"

// Default returns "go-monobank-sdk/vX.Y.Z (linux; go1.26.2)". The version
// is looked up once: debug.ReadBuildInfo walks the linker tables and is
// not free.
var Default = sync.OnceValue(func() string {
	info, _ := debug.ReadBuildInfo() // nil without build info

	return fmt.Sprintf("go-monobank-sdk/%s (%s; %s)", version(info), runtime.GOOS, runtime.Version())
})

// version returns the SDK's version in the build that info describes, or
// [develVersion]. For a module changed by a replace directive it is the
// version that go.mod requires, not that of the replacement.
func version(info *debug.BuildInfo) string {
	if info == nil {
		return develVersion
	}
	for _, dep := range info.Deps {
		if dep.Path == modulePath {
			return dep.Version
		}
	}

	return develVersion
}

var (
	errEmpty = errors.New("the application part is empty")
	errChar  = errors.New("the application part has a character other than a space and visible ASCII")
)

// With returns [Default] with the application's part in front. The form and
// the rule are agreed with monobank-rs. By RFC 9110 a product is a token, and
// characters outside ASCII are obsolete. Spaces and tabs at both ends are
// dropped, then the part has to be visible ASCII and spaces. Unbalanced
// parentheses are left to the caller. An error does not hold the part.
func With(app string) (string, error) {
	// Not TrimSpace, which would drop a line break at an end too and so
	// accept it.
	app = strings.Trim(app, " \t")
	if app == "" {
		return "", errEmpty
	}
	for i := range len(app) {
		if app[i] < ' ' || app[i] > '~' {
			return "", errChar
		}
	}

	return app + " " + Default(), nil
}
