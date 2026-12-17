package money

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// A string with two decimal points is not an amount at all, so it must
// get the "not a valid amount" error, not the fractional-digits error.
func TestParseMajor_secondDotIsNotAValidAmount(t *testing.T) {
	_, err := ParseMajor("1.2.3", currency.UAH)
	assert.EqualErrorf(t, err, `money: "1.2.3" is not a valid amount`, "ParseMajor(%q)", "1.2.3")
}
