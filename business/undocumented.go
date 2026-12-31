package business

import (
	"reflect"
	"sync"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// undocumented is what the package knows of its answers, for the reports of
// undocumented API behaviour. An enum has every value the package has a
// constant for.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	r := undoc.NewRegistry()
	undoc.SensitiveEnum(r, OldPassport, IDCard, ForeignPassport)
	undoc.Enum(r, RegistrySaved, RegistryInProgress, RegistryPrepared, RegistryChangeRequired, RegistryFailed,
		RegistrySucceeded, RegistryFail, RegistryPaymentsDone, RegistryAPILoading, RegistryAdded)
	undoc.Enum(r, OperationDone, OperationPending, OperationDeclined)
	undoc.Enum(r, PaymentDraft, PaymentDeclined, PaymentInStatement)
	undoc.Enum(r, ContactNotFound)
	undoc.Enum(r, ImportLoading, ImportLoaded, ImportFailed, ImportSent, ImportDeleted)
	undoc.Enum(r, RegistryStateInProgress, RegistryStateDone, RegistryStateRejected)
	undoc.Enum(r, RecipientPaymentInProgress, RecipientPaymentDone, RecipientPaymentReversed, RecipientPaymentFailed)
	r.Keys(reflect.TypeFor[statementRow](), reflect.TypeFor[statementItemWire]())
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)

	return &undocopt.Package{
		Client: undoc.ClientBusiness, BaseURL: BaseURL, Models: r,
		Requests: map[string]reflect.Type{
			"POST /ext/v1/payment/prepare":                              reflect.TypeFor[PaymentRequest](),
			"POST /ext/v1/payments/salary/registries":                   reflect.TypeFor[CreateSalaryRegistryRequest](),
			"POST /ext/v2/payments/salary/registries":                   reflect.TypeFor[SubmitSalaryRegistryBatchRequest](),
			"POST /ext/v2/payments/salary/registries/recipients/search": reflect.TypeFor[SearchSalaryRegistryRecipientRequest](),
			"POST /ext/v1/payslips/batch":                               reflect.TypeFor[BatchPayslipRequest](),
			"DELETE /ext/v1/payslips/batch":                             reflect.TypeFor[DeletePayslipsRequest](),
			"POST /ext/v1/salary-contacts":                              reflect.TypeFor[CreateContactRequest](),
			"POST /ext/v1/webhooks":                                     reflect.TypeFor[WebhookRequest](),
			"POST /ext/v2/payments/salary/registries/finalize": reflect.TypeFor[struct {
				RegistryReference string `json:"registryReference"`
			}](),
			"DELETE /ext/v1/salary-contacts/batch": reflect.TypeFor[struct {
				IDs []string `json:"ids"`
			}](),
		},
	}
})

// ReadsAs says which type a report gives.
func (*textOrNumber) ReadsAs() reflect.Type { return reflect.TypeFor[string]() }

// ReadsAs says which type a report gives.
func (*balanceValue) ReadsAs() reflect.Type { return reflect.TypeFor[float64]() }
