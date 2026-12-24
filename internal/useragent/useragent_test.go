package useragent_test

import (
	"regexp"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
)

func TestDefault(t *testing.T) {
	assert.Regexp(t, regexp.MustCompile(`^go-monobank-sdk/\S+ \(`+runtime.GOOS+`; [^()]+\)$`), useragent.Default())
}

// The rule is the one of monobank-rs, from RFC 9110: a product is a token,
// and characters outside ASCII are obsolete. Spaces and tabs at both ends are
// dropped first; what is left is one or more of the bytes 0x20 to 0x7E.

const (
	emptyError = "the application part is empty"
	charError  = "the application part has a character other than a space and visible ASCII"
)

func TestWith(t *testing.T) {
	for _, tc := range []struct{ app, want string }{
		{"a", "a"},
		{"acme-receipts/2.1.0", "acme-receipts/2.1.0"},
		{"Acme Receipts/2.1.0 (test; x86)", "Acme Receipts/2.1.0 (test; x86)"},
		{"a b  c", "a b  c"},
		{"!", "!"},
		{"~", "~"},
		{" app ", "app"},
		{"app\t", "app"},
		{"\tapp", "app"},
		{" \t app/1 \t ", "app/1"},
		// The caller's to get right, as in monobank-rs.
		{"shop (beta", "shop (beta"},
	} {
		got, err := useragent.With(tc.app)
		require.NoError(t, err, "%q", tc.app)
		assert.Equal(t, tc.want+" "+useragent.Default(), got)
	}
}

func requireRefused(t *testing.T, app, want string) {
	t.Helper()
	got, err := useragent.With(app)
	require.EqualError(t, err, want, "%q", app)
	require.Empty(t, got)
}

func TestWith_empty(t *testing.T) {
	for _, app := range []string{"", " ", "   ", "\t", " \t "} {
		requireRefused(t, app, emptyError)
	}
}

// Every byte inside, at the start and at the end.
func TestWith_eachByte(t *testing.T) {
	for b := range 256 {
		c := string([]byte{byte(b)})
		inside, start, end := "MARK"+c+"1", c+"MARK", "MARK"+c
		if b >= 0x20 && b <= 0x7e {
			got, err := useragent.With(inside)
			require.NoError(t, err, "%#x", b)
			require.Equal(t, inside+" "+useragent.Default(), got)

			continue
		}
		requireRefused(t, inside, charError)
		if b != '\t' { // dropped at the ends
			requireRefused(t, start, charError)
			requireRefused(t, end, charError)
			requireRefused(t, c, charError)
		}
	}
}

func TestWith_refused(t *testing.T) {
	apps := []string{
		"MARK\n", "MARK\r\n", "MARK \n", "MARK\n ", "\nMARK", " \n", "MARK\r\nX: y", "MARK\t1", "MARK\v", "MARK\f",
		"крамниця/1", "MARK/1 (крамниця)", "MARK\u2028", "MARK\u2029", "\u00a0", "\u3000 ", "MARK\u00a0", "MARK\u202e1",
		"MARK\ufeff", "MARK😀", "MARK\xff",
	}
	for r := rune(0x80); r <= 0x9f; r++ { // C1
		apps = append(apps, "MARK"+string(r)+"1", "MARK"+string(r))
	}
	for _, app := range apps {
		requireRefused(t, app, charError)
	}
}

var valid = regexp.MustCompile(`^[ -~]+$`)

func FuzzWith(f *testing.F) {
	for _, s := range []string{
		"", " ", "acme/1", "a\r\nX: y", "a\tb", "a\t", "a\n", "\xff", "\u0085", "\u2028", " ї ", "shop (beta", "\x1f", "~", "\x7f", "\x80",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, app string) {
		got, err := useragent.With(app)
		part := app
		for len(part) > 0 && (part[0] == ' ' || part[0] == '\t') {
			part = part[1:]
		}
		for len(part) > 0 && (part[len(part)-1] == ' ' || part[len(part)-1] == '\t') {
			part = part[:len(part)-1]
		}
		if !valid.MatchString(part) {
			require.Error(t, err)
			require.Empty(t, got)

			return
		}
		require.NoError(t, err)
		require.Equal(t, part+" "+useragent.Default(), got)
	})
}
