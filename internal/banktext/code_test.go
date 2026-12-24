package banktext_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
)

func TestCode(t *testing.T) {
	for _, tc := range []struct{ name, s, want string }{
		{"empty", "", ""},
		{"511", strings.Repeat("a", 511), strings.Repeat("a", 511)},
		{"512", strings.Repeat("a", 512), strings.Repeat("a", 512)},
		{"513", strings.Repeat("a", 512) + "b", strings.Repeat("a", 512)},
		{"513 of four bytes", strings.Repeat("🐈", 513), strings.Repeat("🐈", 512)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, banktext.Code(tc.s))
		})
	}
}
