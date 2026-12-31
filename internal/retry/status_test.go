package retry_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
)

// The rule of the issue: 429 and every 5xx but 501 and 505.
func TestTemporary(t *testing.T) {
	for status := range 1000 {
		want := status == 429 || status >= 500 && status <= 599 && status != 501 && status != 505
		assert.Equal(t, want, retry.Temporary(status), status)
	}
}
