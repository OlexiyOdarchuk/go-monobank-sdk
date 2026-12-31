package acquiring

import (
	"encoding/json"
	"reflect"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// undocumented is what the package knows of its answers and of the webhook's
// event, for the reports of undocumented API behaviour.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	return &undocopt.Package{
		Client: undoc.ClientAcquiring, BaseURL: BaseURL, Models: describeModels(), KnownError: knownError,
		Requests: map[string]reflect.Type{
			"POST /api/merchant/invoice/cancel":         reflect.TypeFor[CancelRequest](),
			"POST /api/merchant/invoice/create":         reflect.TypeFor[CreateInvoiceRequest](),
			"POST /api/merchant/invoice/finalize":       reflect.TypeFor[FinalizeRequest](),
			"POST /api/merchant/invoice/payment-direct": reflect.TypeFor[PaymentDirectRequest](),
			"POST /api/merchant/invoice/remove":         reflect.TypeFor[RemoveRequest](),
			"POST /api/merchant/invoice/sync-payment":   reflect.TypeFor[SyncPaymentRequest](),
			"POST /api/merchant/monopay/pubkey-delete":  reflect.TypeFor[MonoPayKeyDeleteRequest](),
			"POST /api/merchant/monopay/pubkey-import":  reflect.TypeFor[MonoPayKeyImportRequest](),
			"POST /api/merchant/pos-transaction-cancel": reflect.TypeFor[POSTransactionCancelRequest](),
			"POST /api/merchant/qr/reset-amount":        reflect.TypeFor[ResetAmountRequest](),
			"POST /api/merchant/subscription/create":    reflect.TypeFor[SubscriptionCreateRequest](),
			"POST /api/merchant/subscription/edit":      reflect.TypeFor[SubscriptionEditRequest](),
			"POST /api/merchant/subscription/remove":    reflect.TypeFor[SubscriptionRemoveRequest](),
			"POST /api/merchant/wallet/payment":         reflect.TypeFor[WalletPaymentRequest](),
		},
	}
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

	// Their decoders read the keys of the types' own tags, some of them
	// leniently.
	type (
		text       = lenient.Text
		invoice    InvoiceStatusResponse
		info       PaymentInfo
		cancelOp   CancelOp
		row        StatementInvoice
		refund     StatementRefund
		t2pPayment T2PPaymentStatusResponse
	)
	keys[PaymentDirectResponse, PaymentDirectResponse](r)
	keys[QRDetails, QRDetails](r)
	keys[InvoiceStatusResponse, struct {
		invoice
		ErrCode text `json:"errCode"`
	}](r)
	keys[PaymentInfo, struct {
		info
		ApprovalCode text `json:"approvalCode"`
		RRN          text `json:"rrn"`
		TranID       text `json:"tranId"`
		Terminal     text `json:"terminal"`
		Country      text `json:"country"`
	}](r)
	keys[CancelOp, struct {
		cancelOp
		ApprovalCode text `json:"approvalCode"`
		RRN          text `json:"rrn"`
	}](r)
	keys[StatementInvoice, struct {
		row
		ApprovalCode text `json:"approvalCode"`
		RRN          text `json:"rrn"`
	}](r)
	keys[StatementRefund, struct {
		refund
		ApprovalCode text `json:"approvalCode"`
		RRN          text `json:"rrn"`
	}](r)
	keys[T2PPaymentStatusResponse, struct {
		t2pPayment
		Currency      text `json:"ccy"`
		Terminal      text `json:"terminal"`
		TransactionID text `json:"transactionId"`
		ApprovalCode  text `json:"approvalCode"`
		RRN           text `json:"rrn"`
		ResponseCode  text `json:"responseCode"`
		CountryCard   text `json:"countryCard"`
	}](r)
	r.ReadsLike(reflect.TypeFor[currency.Code](), reflect.TypeFor[wireCurrency]())
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)

	return r
}

// keys says that T is read by the fields of Wire.
func keys[T, Wire any](r *undoc.Registry) { r.Keys(reflect.TypeFor[T](), reflect.TypeFor[Wire]()) }

// ReadsAs says which type a report gives.
func (*wireCurrency) ReadsAs() reflect.Type { return reflect.TypeFor[int32]() }

// knownError reports whether [AsAPIError] finds a code or a text in body.
func knownError(body []byte) bool {
	var known struct {
		errCodeBody

		ErrorDescription string `json:"errorDescription"`
	}
	if err := json.Unmarshal(body, &known); err != nil && !isTypeMismatch(err) {
		return false
	}

	return known.ErrCode.Text != "" || known.ErrText != "" || known.ErrorDescription != ""
}
