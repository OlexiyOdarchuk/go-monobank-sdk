package money

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

func TestParseMajor_errorShowsInputWithSign(t *testing.T) {
	tests := map[string]string{
		"-":      `money: "-" is not a valid amount`,
		"+":      `money: "+" is not a valid amount`,
		"-.":     `money: "-." is not a valid amount`,
		"+.":     `money: "+." is not a valid amount`,
		"-1.005": `money: "-1.005" has more than 2 fractional digits for UAH`,
		"+1.005": `money: "+1.005" has more than 2 fractional digits for UAH`,
		"-12a":   `money: "-12a" is not a valid amount: unexpected character 'a'`,
		"+12a":   `money: "+12a" is not a valid amount: unexpected character 'a'`,
		"-1.a":   `money: "-1.a" is not a valid amount: unexpected character 'a'`,
		"+1.a":   `money: "+1.a" is not a valid amount: unexpected character 'a'`,
	}
	for input, want := range tests {
		_, err := ParseMajor(input, currency.UAH)
		assert.EqualErrorf(t, err, want, "ParseMajor(%q)", input)
	}
}
