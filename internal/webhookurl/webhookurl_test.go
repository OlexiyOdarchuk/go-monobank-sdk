package webhookurl

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The full table of addresses runs through SetWebHook in personal and
// corporate; this one reaches every branch of Check.
func TestCheck(t *testing.T) {
	invalid, insecure := errors.New("invalid"), errors.New("insecure")
	tests := []struct {
		name, raw string
		want      error
	}{
		{"empty", "", nil},
		{"https with a path", "https://example.com/s3cret", nil},
		{"http on localhost", "http://localhost/s3cret", nil},
		{"http on a loopback IP", "http://[::1]/s3cret", nil},
		{"http on another host", "http://example.com/s3cret", insecure},
		{"unparsable", "https://example.com/s3cret%zz", invalid},
		{"other scheme", "ftp://example.com/s3cret", invalid},
		{"no host", "https:///s3cret", invalid},
		{"userinfo", "https://s3cret@example.com/", invalid},
		{"fragment", "https://example.com/s3cret#", invalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Check(tc.raw, invalid, insecure)
			if tc.want == nil {
				assert.NoError(t, err)

				return
			}
			assert.ErrorIs(t, err, tc.want)
			assert.NotContains(t, err.Error(), "s3cret")
		})
	}
}
