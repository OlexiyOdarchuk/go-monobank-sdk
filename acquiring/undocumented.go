package acquiring

import (
	"encoding/json"
	"reflect"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// undocumented is what the package knows of its answers and of the webhook's
// event, for the reports of undocumented API behaviour.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	return &undocopt.Package{Client: undoc.ClientAcquiring, Models: describeModels(), KnownError: knownError}
})

// describeModels describes the response types. An enum has every value the
// package has a constant for; types that only requests use are left out.
func describeModels() *undoc.Registry {
	r := undoc.NewRegistry()

	undoc.Enum(r, InvoiceCreated, InvoiceProcessing, InvoiceHold, InvoiceSuccess, InvoiceFailure, InvoiceReversed, InvoiceExpired)
	undoc.Enum(r, StatusProcessing, StatusSuccess, StatusFailure, StatusHold)
	undoc.Enum(r, Visa, Mastercard)
	undoc.Enum(r, MethodPAN, MethodApple, MethodGoogle, MethodMonobank, MethodWallet, MethodDirect)
	undoc.Enum(r, WalletNew, WalletCreated, WalletFailed)
	undoc.Enum(r, FiscalSale, FiscalReturn)
	undoc.Enum(r, FiscalNew, FiscalProcess, FiscalDone, FiscalFailed)
	undoc.Enum(r, SourceCheckbox, SourceMonopay, SourceVchasnoKasa)
	undoc.Enum(r, SchemeFull, SchemeBNPLParts4, SchemeBNPLLater30)
	undoc.Enum(r, SplitReceiverActive, SplitReceiverProcessing, SplitReceiverNotActive, SplitReceiverBlocked, SplitReceiverRestricted)
	undoc.Enum(r, SubscriptionActive, SubscriptionCancelled)
	undoc.Enum(r, SubscriptionPaymentNew, SubscriptionPaymentSuccess, SubscriptionPaymentFailed)
	undoc.Enum(r, POSRefundNew, POSRefundProcessing, POSRefundSuccess, POSRefundRejected, POSRefundReversed)
	undoc.Enum(r, T2PPurchase, T2PRefund, T2PReverse)
	undoc.Enum(r, T2PStatusPending, T2PStatusSuccess, T2PStatusRejected, T2PStatusTxpDoesNotAnswer,
		T2PStatusTransactionNotCompleted, T2PStatusFailed)

	// Their decoders read the keys of the types' own tags.
	for _, t := range []reflect.Type{
		reflect.TypeFor[InvoiceStatusResponse](), reflect.TypeFor[CancelOp](), reflect.TypeFor[PaymentDirectResponse](),
		reflect.TypeFor[QRDetails](), reflect.TypeFor[StatementInvoice](), reflect.TypeFor[StatementRefund](),
		reflect.TypeFor[T2PPaymentStatusResponse](),
	} {
		r.Keys(t, t)
	}
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)

	return r
}

// knownError reports whether [AsAPIError] finds a code or a text in body.
func knownError(body []byte) bool {
	var known struct {
		errCodeBody

		ErrorDescription string `json:"errorDescription"`
	}
	if err := json.Unmarshal(body, &known); err != nil && !isTypeMismatch(err) {
		return false
	}

	return known.ErrCode != "" || known.ErrText != "" || known.ErrorDescription != ""
}
