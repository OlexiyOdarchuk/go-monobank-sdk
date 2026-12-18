package undoctest

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

type color string

const (
	colorRed   color = "red"
	colorGreen color = "green"
	colorBlue        = color("blue")
)

const colorPlain = "plain" // untyped: not a color

const (
	colorTyped color = "typed"
	_          color = "ignored"
	colorJoin  color = "jo" + "in"
)

type other string

const otherOne other = "one"

func TestMissingEnums(t *testing.T) {
	pkg := reflect.TypeFor[color]().PkgPath()
	reg := undoc.NewRegistry()
	undoc.Enum(reg, colorRed, colorGreen, colorBlue, colorTyped, colorJoin)
	got, err := MissingEnums(".", pkg, reg)
	require.NoError(t, err)
	assert.Equal(t, []string{"colorJoin = (not a string literal)"}, got)

	reg = undoc.NewRegistry()
	undoc.Enum(reg, colorRed)
	got, err = MissingEnums(".", pkg, reg)
	require.NoError(t, err)
	assert.Equal(t, []string{`colorBlue = "blue"`, "colorGreen = \"green\"", "colorJoin = (not a string literal)",
		`colorTyped = "typed"`}, got)

	// Types that are not registered are not checked.
	assert.NotContains(t, got, `otherOne = "one"`)
	_, _ = colorPlain, otherOne

	_, err = MissingEnums("./does-not-exist", pkg, reg)
	require.Error(t, err)
}
