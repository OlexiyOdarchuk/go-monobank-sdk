package openbanking

import (
	"reflect"
	"sync"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// undocumented is what the package knows of its answers, for the reports of
// undocumented API behaviour. An enum has every value the package has a
// constant for. [SCAApproach] comes only in headers, which are not looked at.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	r := undoc.NewRegistry()
	undoc.Enum(r, ConsentDetailed, ConsentAccountList)
	undoc.Enum(r, ConsentReceived, ConsentRejected, ConsentValid, ConsentExpired, ConsentRevokedByPSU,
		ConsentTerminatedByTPP, ConsentReplacedByTPP)
	undoc.Enum(r, AccessAccountDetails, AccessBalances, AccessTransactions)
	undoc.Enum(r, BalanceInterimAvailable)
	undoc.Enum(r, SCAStarted, SCAFinalised, SCAFailed)
	undoc.Enum(r, StatusReceived, StatusRejected, StatusAcceptedSettlementCompleted,
		StatusAcceptedCreditSettlementCompleted, StatusCancelled)
	undoc.Enum(r, CreditorRNRCT, CreditorPassport, CreditorOther, CreditorUnknown, CreditorUSRC, CreditorTransit,
		CreditorNotApplicable)
	undoc.Enum(r, CertPending, CertApproved, CertRejected)
	r.Keys(reflect.TypeFor[Transaction](), reflect.TypeFor[transactionWire]())
	r.Keys(reflect.TypeFor[CardTransactionDetails](), reflect.TypeFor[cardTransactionWire]())
	r.Leaf(reflect.TypeFor[Date](), undoc.String)
	r.Leaf(reflect.TypeFor[time.Time](), undoc.String)

	return &undocopt.Package{
		Client: undoc.ClientOpenBanking, BaseURL: BaseURLProduction, Models: r,
		Requests: map[string]reflect.Type{
			"POST /v2/consents/account-access":    reflect.TypeFor[CreateConsentRequest](),
			"POST /v2/payments/{paymentProduct}":  reflect.TypeFor[CreatePaymentRequest](),
			"POST /test-integration/cert-request": reflect.TypeFor[CertificateRequest](),
			"POST /test-integration/cert-request/status": reflect.TypeFor[struct {
				CSRPEM string `json:"csrPem"`
			}](),
		},
	}
})

// ReadsAs says which type has the names that it reads.
func (*createdLink) ReadsAs() reflect.Type { return reflect.TypeFor[Href]() }

// ReadsAs says which type a report gives.
func (*lenientLink) ReadsAs() reflect.Type { return reflect.TypeFor[Href]() }

// ReadsAs says which type a report gives.
func (*lenientObject[T]) ReadsAs() reflect.Type { return reflect.TypeFor[T]() }

// ReadsAs says which type a report gives.
func (*lenientTexts) ReadsAs() reflect.Type { return reflect.TypeFor[[]string]() }

// ReadsAs says which type a report gives.
func (*lenientDate) ReadsAs() reflect.Type { return reflect.TypeFor[Date]() }

// ReadsAs says which type a report gives.
func (*lenientTime) ReadsAs() reflect.Type { return reflect.TypeFor[time.Time]() }
