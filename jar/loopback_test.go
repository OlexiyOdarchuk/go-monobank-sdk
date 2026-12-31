package jar_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// The case of a host name does not matter.
func TestNew_localhostInAnyCase(t *testing.T) {
	for base, ok := range map[string]bool{
		"http://localhost": true, "http://LOCALHOST": true, "http://LocalHost:8080": true, "http://localhost.example": false,
	} {
		_, err := jar.New(jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base))
		assert.Equal(t, ok, err == nil, "%s: %v", base, err)
	}
}
