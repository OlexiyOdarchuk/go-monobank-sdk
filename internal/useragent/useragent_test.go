package useragent_test

import (
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
)

func TestDefault(t *testing.T) {
	assert.Regexp(t, regexp.MustCompile(`^go-monobank-sdk/\S+ \(`+runtime.GOOS+`; [^()]+\)$`), useragent.Default())
}

func TestWith(t *testing.T) {
	for _, app := range []string{
		"a", "acme/1.2.3", "acme-receipts/2.1.0 (test; x86)", "крамниця/1", "a b  c", "~", "a\u00a0b",
	} {
		got, err := useragent.With(app)
		require.NoError(t, err, "%q", app)
		assert.Equal(t, app+" "+useragent.Default(), got)
	}
	// Whitespace around the part would not reach the wire, or would break
	// the form.
	got, err := useragent.With(" acme/1 ")
	require.NoError(t, err)
	assert.Equal(t, "acme/1 "+useragent.Default(), got)
}

func TestWith_refused(t *testing.T) {
	for _, app := range []string{"", " ", "   ", "\u00a0", "\u3000 "} {
		_, err := useragent.With(app)
		require.EqualError(t, err, "the application part is empty", "%q", app)
	}
	// Every control character, wherever it stands, and the two Unicode
	// line breaks that are not control characters.
	bad := []rune{'\u2028', '\u2029'}
	for r := rune(0); r <= 0xff; r++ {
		if unicode.Is(unicode.Cc, r) {
			bad = append(bad, r)
		}
	}
	require.Len(t, bad, 2+65)
	for _, r := range bad {
		for _, app := range []string{string(r), "MARK" + string(r), string(r) + "MARK", "MARK" + string(r) + "X: y"} {
			got, err := useragent.With(app)
			require.EqualError(t, err, "the application part has a line break or a control character", "%q", app)
			require.Empty(t, got)
		}
	}
}

func FuzzWith(f *testing.F) {
	for _, s := range []string{"", " ", "acme/1", "a\r\nX: y", "a\tb", "\xff", "\u0085", "\u2028", " ї "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, app string) {
		got, err := useragent.With(app)
		if strings.TrimSpace(app) == "" || strings.ContainsFunc(app, func(r rune) bool {
			return unicode.Is(unicode.Cc, r) || unicode.In(r, unicode.Zl, unicode.Zp)
		}) {
			require.Error(t, err)
			require.Empty(t, got)

			return
		}
		require.NoError(t, err)
		require.Equal(t, strings.TrimSpace(app)+" "+useragent.Default(), got)
	})
}
