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
	"unicode"
)

// develVersion is used when debug.ReadBuildInfo cannot resolve the real
// version (for example, tests or a replaced module).
const develVersion = "(devel)"

// Default returns "go-monobank-sdk/vX.Y.Z (linux; go1.26.2)". The version
// is looked up once: debug.ReadBuildInfo walks the linker tables and is
// not free.
var Default = sync.OnceValue(func() string {
	v := develVersion
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/OlexiyOdarchuk/go-monobank-sdk/v2" {
				v = dep.Version
				break
			}
		}
	}

	return fmt.Sprintf("go-monobank-sdk/%s (%s; %s)", v, runtime.GOOS, runtime.Version())
})

var (
	errEmpty   = errors.New("the application part is empty")
	errControl = errors.New("the application part has a line break or a control character")
)

// With returns [Default] with the application's part in front, the form
// agreed with monobank-rs. An error does not hold the part.
func With(app string) (string, error) {
	// Before the trimming, which would hide a line break at the end.
	if strings.ContainsFunc(app, isControl) {
		return "", errControl
	}
	app = strings.TrimSpace(app)
	if app == "" {
		return "", errEmpty
	}

	return app + " " + Default(), nil
}

func isControl(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }
