package acquiring

import (
	"encoding/json"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// MerchantDetails is the response to GET /api/merchant/details.
type MerchantDetails struct {
	MerchantID   string `json:"merchantId"`
	MerchantName string `json:"merchantName"`
	EDRPOU       string `json:"edrpou"`
}

// Employee is one row from /api/merchant/employee/list. The endpoint
// is described only in the older ReDoc spec
// (api.monobank.ua/docs/acquiring.html); monobank.ua/api-docs has no
// page for it. It is absent from the current spec (v2412) and may
// stop working.
//
// Deprecated: see [Client.Employees].
type Employee struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	ExtRef string `json:"extRef"`
}

// EmployeeList is the wire shape of /api/merchant/employee/list. Like
// [Employee], it is absent from the current spec (v2412) and may stop
// working.
//
// Deprecated: see [Client.Employees].
type EmployeeList struct {
	List []Employee `json:"list"`
}

// ServerKey is the merchant-side pubkey returned by /api/merchant/pubkey.
// Use it to verify webhook signatures.
type ServerKey struct {
	Key string `json:"key"`
}

// QR is one row in /api/merchant/qr/list.
type QR struct {
	ShortQrID string `json:"shortQrId"`
	QrID      string `json:"qrId"`
	// AmountType says who enters the amount: [QRAmountMerchant],
	// [QRAmountClient] or [QRAmountFixed].
	AmountType string `json:"amountType"`
	PageURL    string `json:"pageUrl"`
}

// Possible values of [QR.AmountType].
const (
	// QRAmountMerchant: the merchant sets the amount, with
	// [Client.CreateInvoice] and QrID.
	QRAmountMerchant = "merchant"
	// QRAmountClient: the client enters the amount.
	QRAmountClient = "client"
	// QRAmountFixed: the amount is fixed.
	QRAmountFixed = "fix"
)

// QRList is the wire shape of /api/merchant/qr/list.
type QRList struct {
	List []QR `json:"list"`
}

// QRDetails is the response to /api/merchant/qr/details. The spec requires
// only ShortQrID. A Currency of 0 means that the bank named none: its ccy
// was absent, null, blank, 0 or, in an answer to [Client.QRDetails], a number
// outside 1 to 999.
type QRDetails struct {
	ShortQrID string        `json:"shortQrId"`
	InvoiceID string        `json:"invoiceId,omitempty"`
	Amount    money.Money   `json:"amount,omitempty"`
	Currency  currency.Code `json:"ccy,omitempty"`
}

// UnmarshalJSON attaches Currency to Amount.Code.
func (q *QRDetails) UnmarshalJSON(data []byte) error {
	type raw QRDetails
	var r struct {
		raw
		Currency wireCurrency `json:"ccy"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*q = QRDetails(r.raw)
	q.Currency = currency.Code(r.Currency)
	q.Amount.Code = q.Currency
	return nil
}

// Submerchant is one row in /api/merchant/submerchant/list.
type Submerchant struct {
	Code   string `json:"code"`
	EDRPOU string `json:"edrpou,omitempty"`
	IBAN   string `json:"iban"`
	Owner  string `json:"owner,omitempty"`
}

// SubmerchantList is the wire shape of /api/merchant/submerchant/list.
type SubmerchantList struct {
	List []Submerchant `json:"list"`
}

// AdjustmentType — discount or extra charge.
type AdjustmentType string

// Possible AdjustmentType values.
const (
	AdjustmentDiscount    AdjustmentType = "DISCOUNT"
	AdjustmentExtraCharge AdjustmentType = "EXTRA_CHARGE"
)

// AdjustmentMode — percent or absolute value.
type AdjustmentMode string

// Possible AdjustmentMode values.
const (
	AdjustmentPercent AdjustmentMode = "PERCENT"
	AdjustmentValue   AdjustmentMode = "VALUE"
)

// Adjustment is one discount/extra-charge line attached to an invoice or
// basket item. Stored on the wire as `discounts` (the bank's term),
// renamed here because it encompasses both reductions and surcharges.
type Adjustment struct {
	Type AdjustmentType `json:"type"`
	Mode AdjustmentMode `json:"mode"`
	// Value is read by Mode. For [AdjustmentValue] it is a whole number
	// of kopiykas (300 is 3 UAH). For [AdjustmentPercent] it is a
	// percentage with up to two decimals (10 or 10.5), and the bank
	// rounds the resulting amount to the nearest kopiyka. The least value
	// is 0.01. Any other value is refused with [ErrInvalidDiscount] when
	// the request is sent; round a computed one first, since 0.1+0.2 is
	// 0.30000000000000004. The spec says the bank drops extra digits of a
	// percentage; the SDK refuses them, so that a discount does not change
	// without you knowing.
	Value float64 `json:"value"`
	// Tax is the list of tax rates used for fiscalization. The docs are
	// ambiguous here: the spec gives discounts[].tax the type array and
	// no item type, while basketOrder[].tax and the fiscalization item
	// type their items as integers; the older ReDoc spec has no tax on
	// discounts at all. []int mirrors basketOrder[].tax; if the bank
	// actually expects objects, a non-empty Tax here may be rejected —
	// leave it empty unless you have confirmed the format. The spec also
	// makes this field mandatory for Вчасно.Каса, so with that cash
	// register confirm the format with the bank.
	Tax []int `json:"tax,omitempty"`
}

// BasketItem is one line in a basket order. Tax is the list of tax rates
// used for fiscalization; [WithBasketTax] says when the spec requires it.
type BasketItem struct {
	Name      string       `json:"name"`
	Qty       float64      `json:"qty"`
	Sum       int64        `json:"sum"`
	Total     int64        `json:"total,omitempty"`
	Icon      string       `json:"icon,omitempty"`
	Unit      string       `json:"unit,omitempty"`
	Code      string       `json:"code"`
	Barcode   string       `json:"barcode,omitempty"`
	Header    string       `json:"header,omitempty"`
	Footer    string       `json:"footer,omitempty"`
	Tax       []int        `json:"tax,omitempty"`
	UKTZED    string       `json:"uktzed,omitempty"`
	Discounts []Adjustment `json:"discounts,omitempty"`
	// SplitReceiverID routes this line's funds to a registered split
	// receiver (see GET /api/merchant/split-receiver/list).
	SplitReceiverID string `json:"splitReceiverId,omitempty"`
}

// CancelItem is one line in a cancel/finalize request — a slimmer variant
// of [BasketItem] without basket-only metadata.
type CancelItem struct {
	Name    string  `json:"name"`
	Qty     float64 `json:"qty"`
	Sum     int64   `json:"sum"`
	Code    string  `json:"code"`
	Barcode string  `json:"barcode,omitempty"`
	Header  string  `json:"header,omitempty"`
	Footer  string  `json:"footer,omitempty"`
	Tax     []int   `json:"tax,omitempty"`
	UKTZED  string  `json:"uktzed,omitempty"`
	// SplitReceiverID names the split receiver the refunded line was
	// paid to. The split-scheme cancel docs mark it required for each
	// item ("при частковому поверненні … обовʼязково вказуємо: name,
	// qty, sum, code та splitReceiverId"); outside the split scheme
	// leave it empty. Not used by finalize.
	SplitReceiverID string `json:"splitReceiverId,omitempty"`
}

// MerchantPaymInfo is the marketing/checkout metadata attached to an invoice.
type MerchantPaymInfo struct {
	// Reference is the merchant's own reference, in the spec the number of
	// a receipt or an order. Give every payment attempt a new one, such as
	// "order-42-1", and store it with the order: [Client.Statement] then
	// shows what came of an attempt whose answer was lost. See "Unknown
	// outcomes" in the package documentation.
	//
	// An equal Reference is not enough to take an order for paid: compare
	// the InvoiceID with the one your [Client.CreateInvoice] returned, and
	// the amount and the currency.
	Reference string `json:"reference,omitempty"`
	// Destination is the payment purpose. The spec limits it to 280
	// characters (maxLength); a longer one is refused with
	// [ErrDestinationTooLong].
	Destination string `json:"destination,omitempty"`
	// Comment is the service information field. The spec limits it to
	// 280 characters (maxLength); a longer one is refused with
	// [ErrCommentTooLong].
	Comment        string       `json:"comment,omitempty"`
	CustomerEmails []string     `json:"customerEmails,omitempty"`
	Discounts      []Adjustment `json:"discounts,omitempty"`
	BasketOrder    []BasketItem `json:"basketOrder,omitempty"`
	// Metadata is additional order data. The docs say it "will be
	// available in the statement endpoint" ([StatementInvoice.Metadata]);
	// the invoice status response has no metadata field. The docs type
	// it only as "object" and say nothing about value types; this SDK
	// models it as string→string, so send numbers and booleans in their
	// string form. The spec sets maxItems to 10 on it; more than 10
	// entries are refused with [ErrTooManyMetadata].
	Metadata map[string]string `json:"metadata,omitempty"`
}

// PaymentType selects the operation type; the API default is debit.
//
//   - debit: capture immediately.
//   - hold: authorize now, capture later via [Client.FinalizeInvoice].
//     The hold lasts 9 days and is cancelled if not finalized by then.
//     Invoice create documents hold as working only with ccy 980, and
//     the docs say a QR cash desk takes only debit. The SDK checks
//     neither.
//   - verification (invoice create only): checks the card without
//     moving funds. Amount must be 0 ([ErrInvalidAmount]) and
//     SaveCardData.SaveCard must be true ([ErrSaveCardRequired]).
//
// /payment-direct and /wallet/payment accept only debit and hold:
// [Client.PaymentDirect] and [Client.WalletPayment] refuse verification
// with [ErrInvalidPaymentType].
type PaymentType string

// Possible PaymentType values.
const (
	PaymentDebit        PaymentType = "debit"
	PaymentHold         PaymentType = "hold"
	PaymentVerification PaymentType = "verification"
)

// DisplayType controls how the checkout page is rendered. The only
// value the API currently defines is "iframe" (embeddable checkout);
// an empty value yields the default full-page checkout.
type DisplayType string

// Possible DisplayType values.
const (
	DisplayIframe DisplayType = "iframe"
)

// SaveCardData asks the bank to tokenize the card for future wallet
// payments. Tokenization is disabled by default; monobank support has
// to enable it for the merchant.
type SaveCardData struct {
	SaveCard bool `json:"saveCard"`
	// WalletID is the buyer's wallet identifier, generated by the
	// merchant's backend. The bank may not keep it: if the same card is
	// already tokenized (even under another walletId), the bank returns
	// the walletId of that first token and ignores this one. The
	// walletId in [WalletData] is temporary while its status is "new"
	// and final once it is "created" — persist that returned value and
	// use it for later invoices and [Client.Wallet], not your own.
	WalletID string `json:"walletId,omitempty"`
}

// CreateInvoiceRequest is the body of POST /api/merchant/invoice/create.
type CreateInvoiceRequest struct {
	// Amount is in minor units. Which amounts [Client.CreateInvoice]
	// refuses with [ErrInvalidAmount] depends on PaymentType.
	Amount           int64             `json:"amount"`
	Currency         currency.Code     `json:"ccy,omitempty"`
	MerchantPaymInfo *MerchantPaymInfo `json:"merchantPaymInfo,omitempty"`
	// RedirectURL is the single return address used for both success
	// and failure when SuccessURL/FailURL are not set. When either of
	// those is present, it takes precedence for that outcome.
	RedirectURL string `json:"redirectUrl,omitempty"`
	// SuccessURL overrides RedirectURL for a successful payment. This
	// redirect is disabled by default; monobank support has to enable
	// it for the merchant.
	SuccessURL string `json:"successUrl,omitempty"`
	// FailURL overrides RedirectURL for a failed payment. Disabled by
	// default, like SuccessURL.
	FailURL    string `json:"failUrl,omitempty"`
	WebHookURL string `json:"webHookUrl,omitempty"`
	// Validity is the invoice lifetime in seconds; the default is 24
	// hours. The maximum is 30 days: the spec says a longer value is
	// cut to 30 days, not refused.
	Validity    int64       `json:"validity,omitempty"`
	PaymentType PaymentType `json:"paymentType,omitempty"`
	// QrID puts the amount on a QR cash desk. The docs say such a desk
	// takes only [PaymentDebit]; the SDK does not check that.
	QrID string `json:"qrId,omitempty"`
	Code string `json:"code,omitempty"`
	// SaveCardData with SaveCard true is required for
	// [PaymentVerification]; see [ErrSaveCardRequired].
	SaveCardData    *SaveCardData `json:"saveCardData,omitempty"`
	AgentFeePercent float64       `json:"agentFeePercent,omitempty"`
	// TipsEmployeeID is described only in the older ReDoc spec
	// (api.monobank.ua/docs/acquiring.html); the invoice create pages
	// on monobank.ua/api-docs no longer list it. It is absent from the
	// current spec (v2412) and may stop working.
	//
	// Deprecated: the field is gone from the current spec (v2412); the SDK
	// keeps sending it when set, so existing callers still compile.
	TipsEmployeeID string `json:"tipsEmployeeId,omitempty"`
	// DisplayType selects the checkout rendering (see [DisplayType]);
	// empty means the default full-page checkout.
	DisplayType DisplayType `json:"displayType,omitempty"`
	// WithAppURL asks the API to also return AppURL — a universal link
	// that opens the payment inside the monobank app. The docs say it
	// is not supported for QR payments or verification payments; the SDK
	// does not check that.
	WithAppURL bool `json:"withAppUrl,omitempty"`
}

// CreateInvoiceResponse is the response to POST /api/merchant/invoice/create.
type CreateInvoiceResponse struct {
	InvoiceID string `json:"invoiceId"`
	PageURL   string `json:"pageUrl"`
	// AppURL is a universal link ("https://mbnk.app/or/...") that opens
	// the payment inside the monobank app. (The official docs call it a
	// "monobank://" deep link, but both test and production tokens
	// return the mbnk.app form.) Only returned when the request set
	// WithAppURL.
	AppURL string `json:"appUrl,omitempty"`
}

// InvoiceStatus is the lifecycle state of an invoice.
type InvoiceStatus string

// Possible InvoiceStatus values.
const (
	InvoiceCreated    InvoiceStatus = "created"
	InvoiceProcessing InvoiceStatus = "processing"
	InvoiceHold       InvoiceStatus = "hold"
	InvoiceSuccess    InvoiceStatus = "success"
	InvoiceFailure    InvoiceStatus = "failure"
	InvoiceReversed   InvoiceStatus = "reversed"
	InvoiceExpired    InvoiceStatus = "expired"
)

// PaymentSystem — visa or mastercard.
type PaymentSystem string

// Possible PaymentSystem values.
const (
	Visa       PaymentSystem = "visa"
	Mastercard PaymentSystem = "mastercard"
)

// PaymentMethod is the channel used to pay an invoice.
type PaymentMethod string

// Possible PaymentMethod values.
const (
	MethodPAN      PaymentMethod = "pan"
	MethodApple    PaymentMethod = "apple"
	MethodGoogle   PaymentMethod = "google"
	MethodMonobank PaymentMethod = "monobank"
	MethodWallet   PaymentMethod = "wallet"
	MethodDirect   PaymentMethod = "direct"
)

// PaymentInfo is the card-side detail attached to a successful invoice.
// Fee and AgentFee are in minor units; the currency is inherited from
// the parent [InvoiceStatusResponse.Currency].
type PaymentInfo struct {
	MaskedPan     string        `json:"maskedPan"`
	ApprovalCode  string        `json:"approvalCode,omitempty"`
	RRN           string        `json:"rrn,omitempty"`
	TranID        string        `json:"tranId,omitempty"`
	Terminal      string        `json:"terminal"`
	Bank          string        `json:"bank,omitempty"`
	PaymentSystem PaymentSystem `json:"paymentSystem"`
	PaymentMethod PaymentMethod `json:"paymentMethod"`
	Fee           money.Money   `json:"fee,omitempty"`
	Country       string        `json:"country,omitempty"`
	AgentFee      money.Money   `json:"agentFee,omitempty"`
}

// decodePaymentInfo reads paymentInfo, with codes sent as numbers too. nil
// and null give nil.
func decodePaymentInfo(raw json.RawMessage) (*PaymentInfo, error) {
	if len(raw) == 0 {
		return nil, nil //nolint:nilnil // no paymentInfo is not an error
	}
	var o object
	if json.Unmarshal(raw, &o) == nil && o != nil {
		o.asText("approvalCode", "rrn", "tranId", "terminal", "country")
		var err error
		if raw, err = json.Marshal(o); err != nil {
			return nil, err
		}
	}
	var info *PaymentInfo
	err := json.Unmarshal(raw, &info)

	return info, err
}

// WalletStatus is the tokenization state of a card.
type WalletStatus string

// Possible [WalletStatus] values.
const (
	WalletNew     WalletStatus = "new"
	WalletCreated WalletStatus = "created"
	WalletFailed  WalletStatus = "failed"
)

// WalletData is the tokenization state of a card following an invoice
// where SaveCardData.SaveCard was true.
type WalletData struct {
	CardToken string       `json:"cardToken"`
	WalletID  string       `json:"walletId"`
	Status    WalletStatus `json:"status"`
}

// TipsInfo is the tip amount/recipient on an invoice. Amount is in
// minor units of the invoice's currency (kopecks for UAH). int64
// avoids the 32-bit-platform overflow trap on the bare int type.
// Described only in the older ReDoc spec; the invoice status pages on
// monobank.ua/api-docs no longer list tipsInfo. It is absent from the
// current spec (v2412) and may stop working.
//
// Deprecated: the object is gone from the current spec (v2412); the SDK
// keeps decoding it, so existing callers still compile.
type TipsInfo struct {
	EmployeeID string `json:"employeeId"`
	Amount     int64  `json:"amount,omitempty"`
}

// ProcessingStatus is the state of an operation. One type covers
// several responses, but each documents its own subset:
//
//   - cancel: processing, success, failure;
//   - finalize: success only ("the finalize request was accepted");
//   - payment-direct and wallet/payment: processing, success, failure;
//   - statement rows: hold, processing, success, failure.
//
// sync-payment is not among them: it returns the invoice status shape
// ([InvoiceStatus]).
type ProcessingStatus string

// Possible [ProcessingStatus] values.
const (
	StatusProcessing ProcessingStatus = "processing"
	StatusSuccess    ProcessingStatus = "success"
	StatusFailure    ProcessingStatus = "failure"
	StatusHold       ProcessingStatus = "hold"
)

// CancelOp is one element in the cancel history of an invoice. The spec
// does not require Amount and Currency here: when both are zero, the bank
// did not say how much was returned, which is not the same as nothing. A
// Currency of 0 means that the bank named none: its ccy was absent, null,
// blank, 0 or, in the answer to a call, a number outside 1 to 999. A webhook
// with such a number is an event that cannot be read.
type CancelOp struct {
	Status       ProcessingStatus `json:"status"`
	Amount       money.Money      `json:"amount,omitempty"`
	Currency     currency.Code    `json:"ccy,omitempty"`
	CreatedDate  string           `json:"createdDate"`
	ModifiedDate string           `json:"modifiedDate"`
	ApprovalCode string           `json:"approvalCode,omitempty"`
	RRN          string           `json:"rrn,omitempty"`
	ExtRef       string           `json:"extRef,omitempty"`
}

// UnmarshalJSON attaches Currency to Amount.Code.
func (c *CancelOp) UnmarshalJSON(data []byte) error {
	type raw CancelOp
	var r struct {
		raw
		Currency     wireCurrency `json:"ccy"`
		ApprovalCode lenient.Text `json:"approvalCode"`
		RRN          lenient.Text `json:"rrn"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*c = CancelOp(r.raw)
	c.Currency = currency.Code(r.Currency)
	c.ApprovalCode, c.RRN = string(r.ApprovalCode), string(r.RRN)
	c.Amount.Code = c.Currency
	return nil
}

// InvoiceStatusResponse is the response to GET /api/merchant/invoice/status.
// The monetary fields are typed [money.Money]; Code is filled from
// Currency. CancelList[*].Amount and PaymentInfo.Fee/AgentFee also
// pick up Currency.
type InvoiceStatusResponse struct {
	InvoiceID     string        `json:"invoiceId"`
	Status        InvoiceStatus `json:"status"`
	FailureReason string        `json:"failureReason,omitempty"`
	ErrCode       string        `json:"errCode,omitempty"`
	Amount        money.Money   `json:"amount"`
	Currency      currency.Code `json:"ccy"`
	FinalAmount   money.Money   `json:"finalAmount,omitempty"`
	CreatedDate   string        `json:"createdDate,omitempty"`
	ModifiedDate  string        `json:"modifiedDate,omitempty"`
	Reference     string        `json:"reference,omitempty"`
	Destination   string        `json:"destination,omitempty"`
	CancelList    []CancelOp    `json:"cancelList,omitempty"`
	PaymentInfo   *PaymentInfo  `json:"paymentInfo,omitempty"`
	WalletData    *WalletData   `json:"walletData,omitempty"`
	// Deprecated: see [TipsInfo].
	TipsInfo *TipsInfo `json:"tipsInfo,omitempty"`
}

// UnmarshalJSON attaches Currency to every monetary field — Amount,
// FinalAmount, PaymentInfo.{Fee,AgentFee}. CancelList[i].Amount has
// its own Currency and is populated by its UnmarshalJSON.
func (i *InvoiceStatusResponse) UnmarshalJSON(data []byte) error {
	type raw InvoiceStatusResponse
	var r struct {
		raw
		Currency    wireCurrency    `json:"ccy"`
		ErrCode     lenient.Text    `json:"errCode"`
		PaymentInfo json.RawMessage `json:"paymentInfo"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	info, err := decodePaymentInfo(r.PaymentInfo)
	if err != nil {
		return err
	}
	*i = InvoiceStatusResponse(r.raw)
	i.Currency = currency.Code(r.Currency)
	i.ErrCode = string(r.ErrCode)
	i.PaymentInfo = info
	c := i.Currency
	i.Amount.Code = c
	i.FinalAmount.Code = c
	if i.PaymentInfo != nil {
		i.PaymentInfo.Fee.Code = c
		i.PaymentInfo.AgentFee.Code = c
	}
	return nil
}

// CancelRequest is the body of POST /api/merchant/invoice/cancel.
type CancelRequest struct {
	InvoiceID string `json:"invoiceId"`
	// ExtRef identifies one attempt of a refund: a new one for every
	// request, stored before sending with your own ID of the refund. Do not
	// derive it from the length of CancelList. CancelList of
	// [InvoiceStatusResponse] shows it, that of a statement row does not.
	// When a new attempt is allowed: see "Unknown outcomes" in the package
	// documentation.
	ExtRef string `json:"extRef,omitempty"`
	// Amount is the amount to refund, in minor units, for a partial
	// refund. Zero is left off the wire, and the bank then refunds the
	// whole payment; a negative value is rejected with
	// [ErrInvalidAmount] before sending. For a partial refund prefer
	// [Client.CancelInvoicePartial], which rejects zero too.
	Amount int64        `json:"amount,omitempty"`
	Items  []CancelItem `json:"items,omitempty"`
}

// CancelResponse is the response to POST /api/merchant/invoice/cancel.
type CancelResponse struct {
	// Status is [StatusSuccess], [StatusProcessing] or [StatusFailure]. A refund
	// that failed comes this way too, with a nil error, so check it.
	Status       ProcessingStatus `json:"status"`
	CreatedDate  string           `json:"createdDate"`
	ModifiedDate string           `json:"modifiedDate"`
}

// PartialCancelRequest is the body [Client.CancelInvoicePartial] sends
// to POST /api/merchant/invoice/cancel.
type PartialCancelRequest struct {
	InvoiceID string `json:"invoiceId"`
	// ExtRef identifies one attempt of a refund: a new one for every
	// request, stored before sending with your own ID of the refund. Do not
	// derive it from the length of CancelList. CancelList of
	// [InvoiceStatusResponse] shows it, that of a statement row does not.
	// When a new attempt is allowed: see "Unknown outcomes" in the package
	// documentation.
	ExtRef string `json:"extRef,omitempty"`
	// Amount is the amount to refund, in minor units. Required: zero or
	// a negative value is rejected with [ErrInvalidAmount] before
	// sending.
	Amount int64        `json:"amount"`
	Items  []CancelItem `json:"items,omitempty"`
}

// FinalizeRequest is the body of POST /api/merchant/invoice/finalize.
type FinalizeRequest struct {
	InvoiceID string `json:"invoiceId"`
	// Amount is the amount to capture, in minor units. The current spec
	// (v2412, monobank.ua/api-docs) marks it required, so zero or a
	// negative value is rejected with [ErrInvalidAmount] before sending.
	Amount int64        `json:"amount,omitempty"`
	Items  []CancelItem `json:"items,omitempty"`
}

// FinalizeResponse is the response to POST /api/merchant/invoice/finalize.
type FinalizeResponse struct {
	// Status is always StatusSuccess, which the docs define as "the
	// finalize request was accepted" — not that funds have settled.
	Status ProcessingStatus `json:"status"`
}

// PartialFinalizeRequest is the body [Client.FinalizeInvoicePartial]
// sends to POST /api/merchant/invoice/finalize.
type PartialFinalizeRequest struct {
	InvoiceID string `json:"invoiceId"`
	// Amount is the amount to capture, in minor units. Required: zero or
	// a negative value is rejected with [ErrInvalidAmount] before
	// sending.
	Amount int64        `json:"amount"`
	Items  []CancelItem `json:"items,omitempty"`
}

// RemoveRequest is the body of POST /api/merchant/invoice/remove.
type RemoveRequest struct {
	InvoiceID string `json:"invoiceId"`
}

// FiscalCheckType — sale or return.
type FiscalCheckType string

// Possible FiscalCheckType values.
const (
	FiscalSale   FiscalCheckType = "sale"
	FiscalReturn FiscalCheckType = "return"
)

// FiscalCheckStatus — lifecycle state of fiscalisation.
type FiscalCheckStatus string

// Possible FiscalCheckStatus values.
const (
	FiscalNew     FiscalCheckStatus = "new"
	FiscalProcess FiscalCheckStatus = "process"
	FiscalDone    FiscalCheckStatus = "done"
	FiscalFailed  FiscalCheckStatus = "failed"
)

// FiscalizationSource — which provider fiscalised the check.
type FiscalizationSource string

// Possible FiscalizationSource values.
const (
	SourceCheckbox    FiscalizationSource = "checkbox"
	SourceMonopay     FiscalizationSource = "monopay"
	SourceVchasnoKasa FiscalizationSource = "vchasnokasa"
)

// FiscalCheck is one fiscalised check tied to an invoice.
type FiscalCheck struct {
	ID                  string              `json:"id"`
	Type                FiscalCheckType     `json:"type"`
	Status              FiscalCheckStatus   `json:"status"`
	StatusDescription   string              `json:"statusDescription,omitempty"`
	TaxURL              string              `json:"taxUrl,omitempty"`
	File                string              `json:"file,omitempty"`
	FiscalizationSource FiscalizationSource `json:"fiscalizationSource"`
	// SplitReceiverID identifies the split receiver whose cash register
	// issued the check. Per the spec the bank returns it only for
	// invoices of a terminal with payment splitting; it is empty when
	// the response omits it.
	SplitReceiverID string `json:"splitReceiverId,omitempty"`
}

// FiscalChecksResponse is the response to GET /api/merchant/invoice/fiscal-checks.
type FiscalChecksResponse struct {
	Checks []FiscalCheck `json:"checks"`
}

// ReceiptResponse is the response to GET /api/merchant/invoice/receipt —
// File is a base64 PDF.
type ReceiptResponse struct {
	File string `json:"file"`
}

// CardData is the raw card details supplied with payment-direct. The
// current docs and the older ReDoc spec both mark all three fields
// required, so each is always sent. [Client.PaymentDirect] refuses a value of
// another form with [ErrInvalidRequest], before sending.
type CardData struct {
	// PAN is the card number: 12 to 19 digits without spaces. In test mode the
	// bank takes any number with a valid check digit (the Luhn algorithm); the
	// SDK does not look at that digit.
	PAN string `json:"pan"`
	// Exp is the expiry date as mmyy, four digits without a slash, for
	// example "0642".
	Exp string `json:"exp"`
	// CVV is the card verification code: 3 digits, or 4.
	CVV string `json:"cvv"`
}

// InitiationKind — who initiated the payment (merchant or end-client).
type InitiationKind string

// Possible InitiationKind values.
const (
	InitMerchant InitiationKind = "merchant"
	InitClient   InitiationKind = "client"
)

// PaymentDirectRequest is the body of POST /api/merchant/invoice/payment-direct.
// The schema requires Amount and CardData; the other fields are optional
// there, though the docs make MerchantPaymInfo and RedirectURL required
// in the cases noted on those fields.
type PaymentDirectRequest struct {
	// Amount is the payment in minor units (kopecks for UAH).
	Amount int64 `json:"amount"`
	// Currency is optional: zero leaves ccy off the wire, and the docs
	// define the default as 980 (UAH).
	Currency currency.Code `json:"ccy,omitempty"`
	CardData CardData      `json:"cardData"`
	// MerchantPaymInfo is the order information. The docs make it
	// required while the merchant has an active link to a PRRO (set up in
	// the web cabinet, web.monobank.ua).
	MerchantPaymInfo *MerchantPaymInfo `json:"merchantPaymInfo,omitempty"`
	WebHookURL       string            `json:"webHookUrl,omitempty"`
	// PaymentType is debit (the default) or hold. The docs list no
	// verification for this endpoint, so the SDK refuses it with
	// [ErrInvalidPaymentType].
	PaymentType  PaymentType   `json:"paymentType,omitempty"`
	SaveCardData *SaveCardData `json:"saveCardData,omitempty"`
	// RedirectURL is where the client is sent after the payment. The
	// docs make it required when InitiationKind is client; without it the
	// SDK refuses such a payment with [ErrEmptyRedirectURL].
	RedirectURL    string         `json:"redirectUrl,omitempty"`
	InitiationKind InitiationKind `json:"initiationKind,omitempty"`
}

// PaymentDirectResponse is the response to /payment-direct and, as
// [WalletPaymentResponse], to /wallet/payment.
//
// Check Status first: [StatusSuccess] and [StatusFailure] are final. Send
// the buyer to TDSUrl only when Status is [StatusProcessing] and TDSUrl is
// not empty. Otherwise, while Status is not final, follow the InvoiceID
// with [Client.PollInvoice].
type PaymentDirectResponse struct {
	InvoiceID string `json:"invoiceId"`
	// TDSUrl is the address of the 3-D Secure check. The docs do not say
	// whether it can come with a final Status.
	TDSUrl        string           `json:"tdsUrl,omitempty"`
	Status        ProcessingStatus `json:"status"`
	FailureReason string           `json:"failureReason,omitempty"`
	// ErrCode is the code of a failed payment, as in [InvoiceStatusResponse].
	// It is not in the spec of this answer.
	ErrCode      string        `json:"errCode,omitempty"`
	Amount       money.Money   `json:"amount"`
	Currency     currency.Code `json:"ccy"`
	CreatedDate  string        `json:"createdDate"`
	ModifiedDate string        `json:"modifiedDate"`
}

// UnmarshalJSON attaches Currency to Amount.Code.
func (p *PaymentDirectResponse) UnmarshalJSON(data []byte) error {
	type raw PaymentDirectResponse
	var r struct {
		raw
		Currency wireCurrency `json:"ccy"`
		ErrCode  lenient.Text `json:"errCode"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*p = PaymentDirectResponse(r.raw)
	p.ErrCode = string(r.ErrCode)
	p.Currency = currency.Code(r.Currency)
	p.Amount.Code = p.Currency
	return nil
}

// CardDataType is FPAN or DPAN.
type CardDataType string

// Possible CardDataType values.
const (
	FPAN CardDataType = "FPAN"
	DPAN CardDataType = "DPAN"
)

// SyncCardData is the wire card payload for /sync-payment. PAN, Exp and a CVV
// that is not empty have the form that [CardData] describes.
type SyncCardData struct {
	PAN  string       `json:"pan"`
	Type CardDataType `json:"type"`
	Exp  string       `json:"exp"`
	CVV  string       `json:"cvv,omitempty"`
	// EciIndicator is the result of the authentication, for example "02":
	// 1 to 3 digits.
	EciIndicator string  `json:"eciIndicator"`
	Cavv         string  `json:"cavv,omitempty"`
	Tavv         string  `json:"tavv,omitempty"`
	DsTranID     string  `json:"dsTranId,omitempty"`
	TReqID       string  `json:"tReqID,omitempty"`
	Mit          string  `json:"mit,omitempty"`
	Sst          float64 `json:"sst,omitempty"`
	Tid          string  `json:"tid,omitempty"`
}

// ApplePayPayload is the decrypted Apple Pay data for /sync-payment.
// The older ReDoc spec describes its fields as data taken from the
// Apple Pay crypto-container (DPAN token, ECI, cryptogram), i.e. after
// decryption — not the raw encrypted container. To pass the raw
// container instead, use [WalletPaymentRequest.AToken].
type ApplePayPayload struct {
	Token string `json:"token"`
	// Exp is the expiry date as mmyy, for example "0642".
	Exp string `json:"exp"`
	// EciIndicator is as in [SyncCardData].
	EciIndicator string `json:"eciIndicator"`
	Cryptogram   string `json:"cryptogram,omitempty"`
}

// GooglePayPayload is the decrypted Google Pay data for /sync-payment
// (DPAN token, ECI, cryptogram), as described in the older ReDoc spec.
// To pass the raw Google Pay token instead, use
// [WalletPaymentRequest.GToken].
type GooglePayPayload struct {
	Token string `json:"token"`
	// Exp is the expiry date as mmyy, for example "0642".
	Exp string `json:"exp"`
	// EciIndicator is as in [SyncCardData].
	EciIndicator string `json:"eciIndicator"`
	Cryptogram   string `json:"cryptogram,omitempty"`
}

// SyncMerchantPaymInfo is the order information of a [SyncPaymentRequest].
// The sync-payment spec lists only these two fields of merchantPaymInfo,
// unlike the invoice, payment-direct and wallet/payment requests, which
// take the whole [MerchantPaymInfo]. A type with just the two keeps a
// basket or an email from being sent to an endpoint that has no place
// for them.
type SyncMerchantPaymInfo struct {
	// Reference is as in [MerchantPaymInfo]: a new one for every payment
	// attempt.
	Reference string `json:"reference,omitempty"`
	// Destination is the purpose of the payment, set by the merchant.
	Destination string `json:"destination,omitempty"`
}

// SyncPaymentRequest is the body of POST /api/merchant/invoice/sync-payment.
// The spec gives it no webHookUrl; see [Client.SyncPayment].
type SyncPaymentRequest struct {
	Amount           int64                 `json:"amount"`
	Currency         currency.Code         `json:"ccy"`
	MerchantPaymInfo *SyncMerchantPaymInfo `json:"merchantPaymInfo,omitempty"`
	CardData         *SyncCardData         `json:"cardData,omitempty"`
	ApplePay         *ApplePayPayload      `json:"applePay,omitempty"`
	GooglePay        *GooglePayPayload     `json:"googlePay,omitempty"`
}

// SyncPaymentResponse mirrors InvoiceStatusResponse for the sync-payment case.
type SyncPaymentResponse = InvoiceStatusResponse

// ResetAmountRequest is the body of POST /api/merchant/qr/reset-amount.
type ResetAmountRequest struct {
	QrID string `json:"qrId"`
}

// PaymentScheme is how a paid invoice was funded — a single upfront
// payment or one of the "Pay in parts" (BNPL) schemes.
type PaymentScheme string

// Possible PaymentScheme values.
const (
	SchemeFull        PaymentScheme = "full"          // single upfront payment
	SchemeBNPLParts4  PaymentScheme = "bnpl_parts_4"  // split into 4 parts
	SchemeBNPLLater30 PaymentScheme = "bnpl_later_30" // deferred 30 days
)

// StatementInvoice is one row in /api/merchant/statement.
type StatementInvoice struct {
	InvoiceID string `json:"invoiceId"`
	// Status is hold, processing, success or failure. Only
	// [StatusSuccess] means that the invoice was paid. No status shows
	// a refund: check CancelList too.
	Status        ProcessingStatus `json:"status"`
	MaskedPan     string           `json:"maskedPan"`
	Date          string           `json:"date"`
	PaymentScheme PaymentScheme    `json:"paymentScheme"`
	Amount        money.Money      `json:"amount"`
	ProfitAmount  money.Money      `json:"profitAmount,omitempty"`
	// AgentFee is the agent's commission, present when the invoice was
	// created with agentFeePercent.
	AgentFee     money.Money       `json:"agentFee,omitempty"`
	Currency     currency.Code     `json:"ccy"`
	ApprovalCode string            `json:"approvalCode,omitempty"`
	RRN          string            `json:"rrn,omitempty"`
	Reference    string            `json:"reference,omitempty"`
	ShortQrID    string            `json:"shortQrId,omitempty"`
	Destination  string            `json:"destination,omitempty"`
	CancelList   []StatementRefund `json:"cancelList,omitempty"`
	// SplitReceiverList is the per-receiver breakdown of a split
	// payment; empty outside the split scheme.
	SplitReceiverList []StatementSplitReceiver `json:"splitReceiverList,omitempty"`
	// Metadata echoes back the key→value map (string values) sent in
	// MerchantPaymInfo.Metadata when the invoice was created. The docs
	// type it only as "object", so a value that is not a string is left
	// out, and metadata without a string value or of another type (a
	// string, an array) is nil. The rest of the row decodes as usual.
	Metadata map[string]string `json:"metadata,omitempty"`
}

// UnmarshalJSON attaches Currency to every monetary field — Amount,
// ProfitAmount, AgentFee and the SplitReceiverList amounts — and
// decodes Metadata leniently, so that one unexpected metadata value
// does not fail the whole statement.
func (s *StatementInvoice) UnmarshalJSON(data []byte) error {
	type raw StatementInvoice
	var r struct {
		raw
		// Shadows raw.Metadata: the shallower field wins in encoding/json.
		Metadata     json.RawMessage `json:"metadata"`
		Currency     wireCurrency    `json:"ccy"`
		ApprovalCode lenient.Text    `json:"approvalCode"`
		RRN          lenient.Text    `json:"rrn"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*s = StatementInvoice(r.raw)
	s.Metadata = stringMapOrNil(r.Metadata)
	s.Currency = currency.Code(r.Currency)
	s.ApprovalCode, s.RRN = string(r.ApprovalCode), string(r.RRN)
	c := s.Currency
	s.Amount.Code = c
	s.ProfitAmount.Code = c
	s.AgentFee.Code = c
	for i := range s.SplitReceiverList {
		sr := &s.SplitReceiverList[i]
		sr.Amount.Code = c
		sr.Profit.Code = c
		sr.AgentFee.Code = c
	}
	return nil
}

// stringMapOrNil returns the string values of an object. Values of other
// types are left out: the caller sent strings, so any other value is not
// one of them. It returns nil if there was something but no string, and for
// anything that is not an object, null and an absent field included.
func stringMapOrNil(b json.RawMessage) map[string]string {
	if len(b) == 0 {
		return nil
	}
	var values map[string]any
	if err := json.Unmarshal(b, &values); err != nil || values == nil {
		return nil
	}
	m := make(map[string]string, len(values))
	for k, v := range values {
		if s, ok := v.(string); ok {
			m[k] = s
		}
	}
	if len(m) == 0 && len(values) > 0 {
		return nil
	}
	return m
}

// StatementSplitReceiver is one receiver's share of a split payment in
// a statement row. All amounts are in minor units of the row's
// currency, which [StatementInvoice.UnmarshalJSON] attaches.
type StatementSplitReceiver struct {
	// SplitReceiverID is the split receiver's identifier (reference).
	SplitReceiverID string `json:"splitReceiverId"`
	// Amount is the part of the payment split to this receiver.
	Amount money.Money `json:"amount"`
	// Profit is what the receiver gets on its account after settlement
	// with the bank.
	Profit money.Money `json:"profit"`
	// AgentFee is the agent's commission on this part, present when the
	// invoice was created with agentFeePercent.
	AgentFee money.Money `json:"agentFee,omitempty"`
}

// StatementRefund is one cancel record nested in StatementInvoice.
type StatementRefund struct {
	Amount       money.Money   `json:"amount"`
	Currency     currency.Code `json:"ccy"`
	Date         string        `json:"date"`
	ApprovalCode string        `json:"approvalCode,omitempty"`
	RRN          string        `json:"rrn,omitempty"`
	MaskedPan    string        `json:"maskedPan"`
}

// UnmarshalJSON attaches Currency to Amount.Code.
func (s *StatementRefund) UnmarshalJSON(data []byte) error {
	type raw StatementRefund
	var r struct {
		raw
		Currency     wireCurrency `json:"ccy"`
		ApprovalCode lenient.Text `json:"approvalCode"`
		RRN          lenient.Text `json:"rrn"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	*s = StatementRefund(r.raw)
	s.Currency = currency.Code(r.Currency)
	s.ApprovalCode, s.RRN = string(r.ApprovalCode), string(r.RRN)
	s.Amount.Code = s.Currency
	return nil
}

// StatementResponse is the wire shape of /api/merchant/statement.
type StatementResponse struct {
	List []StatementInvoice `json:"list"`
}

// WalletCard is one tokenised card in a wallet.
type WalletCard struct {
	CardToken string `json:"cardToken"`
	MaskedPan string `json:"maskedPan"`
	Country   string `json:"country,omitempty"`
}

// WalletResponse is the wire shape of GET /api/merchant/wallet.
type WalletResponse struct {
	Wallet []WalletCard `json:"wallet"`
}

// WalletPaymentRequest is the body of POST /api/merchant/wallet/payment.
//
// Besides a saved card (CardToken), the Google Pay and Apple Pay guides
// route their raw payment tokens through this endpoint (GToken,
// AToken). Set exactly one of CardToken, GToken, AToken.
type WalletPaymentRequest struct {
	// CardToken is the saved card's token. The endpoint schema marks it
	// required, but the Google Pay guide's example omits it, so it is
	// left off the wire when empty.
	CardToken   string        `json:"cardToken,omitempty"`
	Amount      int64         `json:"amount"`
	Currency    currency.Code `json:"ccy"`
	RedirectURL string        `json:"redirectUrl,omitempty"`
	WebHookURL  string        `json:"webHookUrl,omitempty"`
	// InitiationKind is required by /api/merchant/wallet/payment: it
	// tells the API whether the client is present (client) or the
	// charge is merchant-initiated (merchant). No omitempty — the API
	// rejects the request when it is absent.
	InitiationKind   InitiationKind    `json:"initiationKind"`
	MerchantPaymInfo *MerchantPaymInfo `json:"merchantPaymInfo,omitempty"`
	// PaymentType is debit (the default) or hold; the SDK refuses
	// verification with [ErrInvalidPaymentType].
	PaymentType PaymentType `json:"paymentType,omitempty"`
	// GToken is the Google Pay payment token, passed as the stringified
	// JSON Google returns (the guide's example: "gToken":
	// "{\"signature\":…}"). Documented only in the Google Pay guide,
	// not in the endpoint schema; the guide also says Google's test
	// tokens are not supported. The guide's example carries no
	// initiationKind, but the schema marks it required — unverified
	// which one the server enforces.
	GToken string `json:"gToken,omitempty"`
	// AToken is the encrypted Apple Pay payment data, passed as a
	// string. Documented only in the Apple Pay guide, which names the
	// parameter "aToken" in its text but writes "atoken" in its example;
	// the SDK sends "aToken". Unverified which spelling the server
	// accepts.
	AToken string `json:"aToken,omitempty"`
}

// WalletPaymentResponse is the response to wallet/payment.
type WalletPaymentResponse = PaymentDirectResponse
