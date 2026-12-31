package business

import (
	"reflect"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc/undoctest"
)

func TestUndocumented_Models(t *testing.T) {
	undoctest.Models(t, reflect.TypeFor[Client]().PkgPath(), undocumented(),
		reflect.TypeFor[[]accountAnswer](),
		reflect.TypeFor[accountAnswer](),
		reflect.TypeFor[[]balancePointAnswer](),
		reflect.TypeFor[payslipAnswer[uploadAnswer]](),
		reflect.TypeFor[payslipAnswer[sendAnswer]](),
		reflect.TypeFor[payslipAnswer[importStatusAnswer]](),
		reflect.TypeFor[contactsAnswer](),
		reflect.TypeFor[Contact](),
		reflect.TypeFor[PaymentPrepared](),
		reflect.TypeFor[PaymentState](),
		reflect.TypeFor[SalaryRegistryRecipientSearchResponse](),
		reflect.TypeFor[SalaryRegistryCreated](),
		reflect.TypeFor[[]SalaryRegistryType](),
		reflect.TypeFor[SalaryRegistryStatus](),
		reflect.TypeFor[SalaryRegistryBatchAccepted](),
		reflect.TypeFor[[]statementRow](),
		reflect.TypeFor[statementRow](),
	)
}
