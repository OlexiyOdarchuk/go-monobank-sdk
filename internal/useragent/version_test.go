package useragent

import (
	"runtime/debug"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVersion(t *testing.T) {
	const path = "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	app := debug.Module{Path: "example.com/app", Version: "v9.0.0"}
	first := &debug.Module{Path: "example.com/a", Version: "v1.0.0"}
	last := &debug.Module{Path: path + "/otelmonobank", Version: "v3.0.0"}
	for _, tc := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"no build info", nil, "(devel)"},
		{"empty", &debug.BuildInfo{}, "(devel)"},
		{"dependency", &debug.BuildInfo{Main: app, Deps: []*debug.Module{first, {Path: path, Version: "v2.3.0"}, last}}, "v2.3.0"},
		{"replaced dependency", &debug.BuildInfo{Main: app, Deps: []*debug.Module{
			{Path: path, Version: "v2.3.0", Replace: &debug.Module{Path: "../sdk", Version: "v0.0.1"}},
		}}, "v2.3.0"},
		{"other dependencies only", &debug.BuildInfo{Main: app, Deps: []*debug.Module{first, last}}, "(devel)"},
		{"main module", &debug.BuildInfo{Main: debug.Module{Path: path, Version: "v2.3.1"}, Deps: []*debug.Module{first}}, "(devel)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, version(tc.info))
		})
	}
}

// The tests are built from the SDK's own module, which is not a dependency
// of itself. Default has the same version.
func TestVersion_ofThisBuild(t *testing.T) {
	assert.Equal(t, "(devel)", Version())
	assert.True(t, strings.HasPrefix(Default(), "go-monobank-sdk/"+Version()+" ("), Default())
}
