package bank

import (
	"reflect"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

func TestUndocumented_Models(t *testing.T) {
	undoctest.Models(t, reflect.TypeFor[Client]().PkgPath(), undocumented(),
		reflect.TypeFor[Rates](),
		reflect.TypeFor[bankSyncResponse](),
		reflect.TypeFor[ClientInfo](),
		reflect.TypeFor[Transactions](),
	)
}
