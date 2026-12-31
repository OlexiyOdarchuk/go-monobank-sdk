package openbanking

import (
	"reflect"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

func TestUndocumented_Models(t *testing.T) {
	undoctest.Models(t, reflect.TypeFor[Client]().PkgPath(), undocumented(),
		reflect.TypeFor[AccountsResponse](),
		reflect.TypeFor[BalancesResponse](),
		reflect.TypeFor[statementWire](),
		reflect.TypeFor[CreateConsentResponse](),
		reflect.TypeFor[StartAuthorisationResponse](),
		reflect.TypeFor[Consent](),
		reflect.TypeFor[ConsentStatusResponse](),
		reflect.TypeFor[CreatePaymentResponse](),
		reflect.TypeFor[Payment](),
		reflect.TypeFor[PaymentStatusResponse](),
		reflect.TypeFor[PaymentAuthorisationsResponse](),
		reflect.TypeFor[AuthorisationStatusResponse](),
		reflect.TypeFor[CertificateRequestResponse](),
		reflect.TypeFor[CertificateStatusResponse](),
	)
}
