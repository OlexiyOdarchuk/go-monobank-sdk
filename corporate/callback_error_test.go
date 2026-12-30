package corporate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateCallbackURLErrorText(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want error
	}{
		{"unparseable", "https://hooks.example/private-part\x7f", ErrInvalidCallback},
		{"other scheme", "ftp://hooks.example/private-part", ErrInvalidCallback},
		{"no host", "https:///private-part", ErrInvalidCallback},
		{"plain http", "http://hooks.example/private-part", ErrInsecureCallback},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCallbackURL(tc.url, false)
			require.ErrorIs(t, err, tc.want)
			assert.NotContains(t, err.Error(), "hooks.example")
			assert.NotContains(t, err.Error(), "private-part")
		})
	}
}
