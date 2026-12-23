package undoc

import (
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const (
	modulePath = "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	sdkName    = "go-monobank-sdk"
)

// moduleVersion is the SDK's version as the build records it ("v2.3.0"),
// or "(devel)" when it records none (the SDK's own tests) or the module
// is replaced: a replaced module's version does not say which code it
// is.
var moduleVersion = sync.OnceValue(func() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == modulePath {
				return versionOf(dep)
			}
		}
	}

	return "(devel)"
})

func versionOf(dep *debug.Module) string {
	if dep.Replace != nil || dep.Version == "" {
		return "(devel)"
	}

	return dep.Version
}

// SDKField is the SDK and its version for an issue form, spelled as in
// a report: "go-monobank-sdk 2.3.0", or "go-monobank-sdk (devel)".
func SDKField() string { return sdkName + " " + strings.TrimPrefix(moduleVersion(), "v") }

// PlatformField is the OS, the architecture and the Go version for an
// issue form, such as "linux/amd64 go1.26.2".
func PlatformField() string { return runtime.GOOS + "/" + runtime.GOARCH + " " + runtime.Version() }

// env is what a report says about the build and the day.
type env struct {
	// version is the module version as Go spells it ("v2.3.0").
	version   string
	goos      string
	goarch    string
	goVersion string
	date      string
}

func currentEnv() env {
	return env{
		version:   moduleVersion(),
		goos:      runtime.GOOS,
		goarch:    runtime.GOARCH,
		goVersion: runtime.Version(),
		date:      time.Now().UTC().Format(time.DateOnly),
	}
}

// sdk is the SDK and its version, on the wire and in the issue form:
// "go-monobank-sdk 2.3.0". A version that is not a plain release
// ("(devel)", a pre-release, a pseudo-version) stays as it is, and
// validation refuses it, so such a build only warns.
func (e env) sdk() string { return sdkName + " " + strings.TrimPrefix(e.version, "v") }

func (e env) platformField() string { return e.goos + "/" + e.goarch + " " + e.goVersion }
