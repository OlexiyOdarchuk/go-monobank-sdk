package banktext_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
)

func TestFirst(t *testing.T) {
	for _, tc := range []struct {
		name, s string
		n       int
		want    string
	}{
		{"empty", "", 3, ""},
		{"none", "abc", 0, ""},
		{"shorter", "ab", 3, "ab"},
		{"equal", "abc", 3, "abc"},
		{"longer", "abcd", 3, "abc"},
		{"two bytes each", "їжак", 3, "їжа"},
		{"four bytes each", strings.Repeat("🐈", 4), 3, strings.Repeat("🐈", 3)},
		{"last one of four bytes", "ab🐈c", 3, "ab🐈"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, banktext.First(tc.s, tc.n))
		})
	}
}
