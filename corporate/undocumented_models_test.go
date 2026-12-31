package corporate

import (
	"reflect"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

func TestUndocumented_Models(t *testing.T) {
	undoctest.Models(t, reflect.TypeFor[Client]().PkgPath(), undocumented(),
		reflect.TypeFor[bank.ClientInfo](),
		reflect.TypeFor[statement.Page](),
		reflect.TypeFor[TokenRequest](),
		reflect.TypeFor[AccessStatus](),
		reflect.TypeFor[GrantRevokeResponse](),
		reflect.TypeFor[grantsWire](),
		reflect.TypeFor[monoIDWire](),
		reflect.TypeFor[ProviderInfo](),
		reflect.TypeFor[RegistrationResponse](),
		reflect.TypeFor[RegistrationStatusResponse](),
		reflect.TypeFor[RegistrationCancelResponse](),
		reflect.TypeFor[Settings](),
		reflect.TypeFor[SignatureCreateResponse](),
		reflect.TypeFor[signatureStatusWire](),
	)
}
