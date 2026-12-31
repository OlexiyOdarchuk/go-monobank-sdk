package personal

import (
	"reflect"
	"sync"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/statement"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// undocumented is what the package knows of its answers, for the reports of
// undocumented API behaviour. An enum has every value the package has a
// constant for.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	r := undoc.NewRegistry()
	undocopt.BankModels(r)
	undoc.Enum(r, PaymentReceiverIBAN, PaymentReceiverCard, PaymentReceiverPhone)
	undoc.Enum(r, PaymentAwaitingConfirmation, PaymentConfirmed, PaymentProcessing, PaymentSuccess,
		PaymentPartiallyCompleted, PaymentFailed, PaymentDeclined, PaymentExpired, PaymentCancelled)
	undoc.Enum(r, PaymentCardIron, PaymentCardPlatinum, PaymentCardPersonal, PaymentCardWhite, PaymentCardFOP, PaymentCardOther)
	undoc.Enum(r, PaymentLegPlanned, PaymentLegProcessing, PaymentLegSuccess, PaymentLegFailed)
	r.Keys(reflect.TypeFor[PaymentCreateResponse](), reflect.TypeFor[paymentCreateWire]())
	r.Keys(reflect.TypeFor[PaymentStatus](), reflect.TypeFor[paymentStatusWire]())
	r.Leaf(reflect.TypeFor[time.Time](), undoc.String)
	r.Keys(reflect.TypeFor[statement.Page](), reflect.TypeFor[[]bank.Transaction]())

	return &undocopt.Package{
		Client: undoc.ClientPersonal, BaseURL: "https://api.monobank.ua", Models: r,
		Requests: map[string]reflect.Type{
			"POST /personal/payment/create": reflect.TypeFor[PaymentCreateRequest](),
			"POST /personal/payment/status": reflect.TypeFor[paymentIDRequest](),
			"POST /personal/payment/cancel": reflect.TypeFor[paymentIDRequest](),
			// The filter is the caller's JSON: its name is shown as "?".
			"POST /personal/webhook": reflect.TypeFor[struct {
				WebHookURL string `json:"webHookUrl"`
			}](),
		},
	}
})
