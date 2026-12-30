package personal_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// A list prints its elements' masked views, also behind a pointer in a
// struct, a slice or a map.
func TestPaymentLegsAreMasked(t *testing.T) {
	leg := personal.PaymentLeg{MaskedPAN: "MARK1234", Status: personal.PaymentLegSuccess}
	masktest.Run(t, []masktest.Case{
		{V: personal.PaymentLegs{leg}, Want: "[{status:success}]"},
		{V: personal.PaymentLegs{leg, leg}, Want: "[{status:success} {status:success}]"},
	})
}
