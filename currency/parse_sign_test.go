package currency

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// ISO 4217 numeric codes are digits only: a sign is not part of the code.
func TestParse_numericCodeRejectsSign(t *testing.T) {
	for _, s := range []string{"+980", "-980"} {
		_, ok := Parse(s)
		assert.Falsef(t, ok, "Parse(%q) must not accept a signed numeric code", s)
	}
}
