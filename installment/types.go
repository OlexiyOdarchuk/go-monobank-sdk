package installment

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// OrderState is the overall state of an order (the state field in
// the callback and in [OrderStateInfo]).
type OrderState string

// Possible OrderState values.
const (
	StateSuccess   OrderState = "SUCCESS"
	StateFail      OrderState = "FAIL"
	StateInProcess OrderState = "IN_PROCESS"
)

// IsTerminal reports whether the order has reached a final overall
// state — SUCCESS or FAIL — and will not change further. IN_PROCESS
// (and any unrecognized future state) is treated as non-terminal, so
// callers keep polling rather than declaring a result prematurely.
func (s OrderState) IsTerminal() bool {
	return s == StateSuccess || s == StateFail
}

// IsSuccess reports whether the order completed successfully. It is true also
// for one that was returned: the state is then SUCCESS with [SubReturned]. To
// decide about goods or money use [OrderStateInfo.IsPaid].
func (s OrderState) IsSuccess() bool { return s == StateSuccess }

// OrderSubState is the detailed state of an order.
type OrderSubState string

// Possible OrderSubState values.
const (
	// Success branch.
	SubActive   OrderSubState = "ACTIVE"
	SubDone     OrderSubState = "DONE"
	SubReturned OrderSubState = "RETURNED"

	// IN_PROCESS branch.
	SubWaitingForClient       OrderSubState = "WAITING_FOR_CLIENT"
	SubWaitingForStoreConfirm OrderSubState = "WAITING_FOR_STORE_CONFIRM"

	// FAIL branch.
	SubClientNotFound           OrderSubState = "CLIENT_NOT_FOUND"
	SubExceededSumLimit         OrderSubState = "EXCEEDED_SUM_LIMIT"
	SubPayPartsAreNotAcceptable OrderSubState = "PAY_PARTS_ARE_NOT_ACCEPTABLE"
	SubExistsOtherOpenOrder     OrderSubState = "EXISTS_OTHER_OPEN_ORDER"
	SubNotEnoughMoneyForDebit   OrderSubState = "NOT_ENOUGH_MONEY_FOR_INIT_DEBIT"
	SubClientPushTimeout        OrderSubState = "CLIENT_PUSH_TIMEOUT"
	SubFraudRejected            OrderSubState = "FRAUD_REJECTED"
	SubRejectedByClient         OrderSubState = "REJECTED_BY_CLIENT"
	SubRejectedByStore          OrderSubState = "REJECTED_BY_STORE"
	SubFail                     OrderSubState = "FAIL"
	SubRestrictedByRisks        OrderSubState = "RESTRICTED_BY_RISKS"
	// SubConfirmTimeExpired: a QR cart was not scanned within its
	// 15-minute lifetime. Documented only in the QR-flow prose, not in
	// the order_sub_state enum of the schema.
	SubConfirmTimeExpired OrderSubState = "CONFIRM_TIME_EXPIRED"
)

// InvoiceSource is the sales channel for CreateOrderRequest.Invoice.
type InvoiceSource string

// Possible InvoiceSource values. On a create request only Internet and
// Store are valid; Checkout and Marketplace appear only on the
// response side (OrderShortInfo.Source).
const (
	SourceInternet    InvoiceSource = "INTERNET"
	SourceStore       InvoiceSource = "STORE"
	SourceCheckout    InvoiceSource = "CHECKOUT"
	SourceMarketplace InvoiceSource = "MARKETPLACE"
)

// CreateOrderRequest is the body of POST /api/order/create.
//
// [Client.CreateOrder] checks the limits that the spec states, and a few
// of its own, before it sends the request; its godoc lists them.
type CreateOrderRequest struct {
	StoreOrderID                 string                        `json:"store_order_id"`
	ClientPhone                  string                        `json:"client_phone"`
	TotalSum                     Money                         `json:"total_sum"`
	Invoice                      CreateOrderInvoice            `json:"invoice"`
	AvailablePrograms            []Program                     `json:"available_programs"`
	Products                     []Product                     `json:"products"`
	ResultCallback               string                        `json:"result_callback,omitempty"`
	AdditionalParams             *CreateAdditionalParams       `json:"additional_params,omitempty"`
	FinancialCompanyMerchantInfo *FinancialCompanyMerchantInfo `json:"financial_company_merchant_info,omitempty"`
}

// CreateOrderInvoice is the invoice that travels with the order.
// Source is the sales channel (INTERNET or STORE).
type CreateOrderInvoice struct {
	Number  string        `json:"number"`
	Date    string        `json:"date"`
	Source  InvoiceSource `json:"source"`
	PointID string        `json:"point_id,omitempty"`
}

// Program is one available installment program: a list of the
// number-of-parts options (3 to 25 inclusive).
type Program struct {
	// The spec marks Type as deprecated and unused. When Type is empty,
	// [Client.CreateOrder] sends "payment_installments", the spec's
	// example: the sandbox wanted the field (seen on 2026-12-24). Set it in
	// a request that you build without CreateOrder.
	Type                string `json:"type,omitempty"`
	AvailablePartsCount []int  `json:"available_parts_count"`
}

// Product is one item in the order.
type Product struct {
	// Name has 1 to 500 characters, not only whitespace.
	Name string `json:"name"`
	// Count is from 1 to 2147483647, an int32 in the spec.
	Count int `json:"count"`
	// Sum is the price of one unit, at least 0.01 UAH.
	Sum Money `json:"sum"`
}

// CreateQRCartRequest is the body of POST /api/v1/qr/cart. The cart
// is attached to a QR code that already belongs to the store, so
// there is no phone number and no program list — the client picks
// the installment terms in the app after scanning. All four fields
// are required.
type CreateQRCartRequest struct {
	QRID string `json:"qr_id"`
	// StoreOrderID is documented with format uuid (unlike the
	// free-form store_order_id of /api/order/create): 8-4-4-4-12
	// hexadecimal digits with hyphens, in either case. Anything else,
	// the nil UUID included, is [ErrInvalidStoreOrderID]. It must be
	// unique per cart: reusing one returns 409, even after the cart
	// was cancelled.
	StoreOrderID string `json:"store_order_id"`
	// Products is the same [Product] schema as in /api/order/create;
	// at least one item is required.
	Products []Product `json:"products"`
	// ResultCallback is required here, unlike in /api/order/create.
	ResultCallback string `json:"result_callback"`
}

// CancelQRCartRequest is the body of POST /api/v1/qr/cart/cancel.
type CancelQRCartRequest struct {
	QRID string `json:"qr_id"`
}

// CreateAdditionalParams holds optional parameters of the create
// request.
//
// NDS and ExtInitialSum are pointers so that an unset amount is
// omitted from the payload. A plain [Money] (a struct) cannot be
// omitted by encoding/json even with omitempty, which would send a
// spurious "0.00" for VAT / initial-sum the caller never provided.
type CreateAdditionalParams struct {
	// SellerPhone is + and 1 to 15 digits, or empty.
	SellerPhone string `json:"seller_phone,omitempty"`
	// NDS is 0 or more.
	NDS *Money `json:"nds,omitempty"`
	// ExtInitialSum is 0 or more.
	ExtInitialSum *Money `json:"ext_initial_sum,omitempty"`
}

// FinancialCompanyMerchantInfo holds the merchant's details for the
// financial company.
type FinancialCompanyMerchantInfo struct {
	StoreName   string `json:"store_name,omitempty"`
	EDRPOUCode  string `json:"edrpou_code,omitempty"`
	IBANAccount string `json:"iban_account,omitempty"`
}

// CreateOrderResponse is the response of /api/order/create.
type CreateOrderResponse struct {
	OrderID string `json:"order_id"`
}

// RequestWithOrderIdentifier is the shared body for endpoints that
// operate on order_id (state/info/data/confirm/reject/check_paid).
type RequestWithOrderIdentifier struct {
	OrderID string `json:"order_id"`
}

// OrderStateInfo is the response of /api/order/state, /confirm,
// /reject.
type OrderStateInfo struct {
	OrderID       string        `json:"order_id"`
	State         OrderState    `json:"state"`
	OrderSubState OrderSubState `json:"order_sub_state"`
	Message       string        `json:"message,omitempty"`
}

// IsWaitingForStoreConfirm reports whether the client has accepted the order
// and it waits for the store: IN_PROCESS with WAITING_FOR_STORE_CONFIRM, the
// moment to hand over the goods and call [Client.ConfirmOrder]. For a
// callback, ask [Client.OrderState] first: a callback can be sent again.
func (i OrderStateInfo) IsWaitingForStoreConfirm() bool {
	return i.State == StateInProcess && i.OrderSubState == SubWaitingForStoreConfirm
}

// IsPaid reports whether the sale went through and was not returned: SUCCESS
// with ACTIVE (the plan is active) or DONE (the client has paid it off). It is
// false for a returned order, which is SUCCESS too, and for an order_sub_state
// that is missing or not known here. Whether the client has paid all the parts
// is [Client.CheckPaid].
//
// It is the moment to hand over the goods of a QR cart. Those of an order made
// with [Client.CreateOrder] are handed over earlier, see
// [OrderStateInfo.IsWaitingForStoreConfirm].
func (i OrderStateInfo) IsPaid() bool {
	return i.State == StateSuccess && (i.OrderSubState == SubActive || i.OrderSubState == SubDone)
}

// OrderShortInfo is the response of /api/order/info (deprecated) and
// /api/order/data.
type OrderShortInfo struct {
	TotalSum        Money         `json:"total_sum"`
	Source          InvoiceSource `json:"source,omitempty"`
	InvoiceNumber   string        `json:"invoice_number,omitempty"`
	InvoiceDate     string        `json:"invoice_date,omitempty"`
	PointID         string        `json:"point_id,omitempty"`
	StoreOrderID    string        `json:"store_order_id,omitempty"`
	CreateTimestamp string        `json:"create_timestamp,omitempty"`
	ReverseList     []Reverse     `json:"reverse_list,omitempty"`
	MaskedCard      string        `json:"maskedCard,omitempty"`
	IBAN            string        `json:"iban,omitempty"`
}

// Reverse is a single refund in the OrderShortInfo.ReverseList.
type Reverse struct {
	Sum       Money  `json:"sum"`
	Timestamp string `json:"timestamp"`
}

// CheckInstallmentsResponse is the response of /api/order/check/paid.
type CheckInstallmentsResponse struct {
	FullyPaid                bool `json:"fully_paid"`
	BankCanReturnMoneyToCard bool `json:"bank_can_return_money_to_card"`
}

// ReturnRequest is the body of /api/order/return.
type ReturnRequest struct {
	OrderID           string                  `json:"order_id"`
	Sum               Money                   `json:"sum"`
	StoreReturnID     string                  `json:"store_return_id"`
	ReturnMoneyToCard bool                    `json:"return_money_to_card"`
	AdditionalParams  *ReturnAdditionalParams `json:"additional_params,omitempty"`
}

// ReturnAdditionalParams holds optional return parameters. NDS is a
// pointer for the same reason as [CreateAdditionalParams.NDS]: a plain
// [Money] struct cannot be omitted and would send a spurious "0.00".
type ReturnAdditionalParams struct {
	NDS *Money `json:"nds,omitempty"`
}

// ReturnResponse is the response of /api/order/return.
type ReturnResponse struct {
	// Status is "OK" on success, the only value the spec documents.
	// [Client.ReturnOrder] returns an answer with another one beside an
	// error.
	Status string `json:"status"`
}

// ValidateClientRequest is the body of /api/client/validate and
// /api/v2/client/validate.
type ValidateClientRequest struct {
	Phone string `json:"phone"`
}

// ValidateClientResponse is the response of /api/client/validate
// (legacy). It carries the full client info when found.
type ValidateClientResponse struct {
	Found  bool        `json:"found"`
	Client *ClientInfo `json:"client,omitempty"`
}

// ClientInfo holds the basic client info (for the legacy
// /api/client/validate). Not to be confused with [Client] — that is
// the SDK client itself.
type ClientInfo struct {
	FirstName  string `json:"first_name,omitempty"`
	LastName   string `json:"last_name,omitempty"`
	MiddleName string `json:"middle_name,omitempty"`
	INN        string `json:"inn,omitempty"`
}

// LogValue redacts the personal data on a ClientInfo so a
// Debug-level slog.Info call does not leak full name / INN into
// the log aggregator. Each name keeps its first letter; the INN is
// dropped entirely, as everywhere in the SDK.
func (c ClientInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("first_name", redact.Name(c.FirstName)),
		slog.String("last_name", redact.Name(c.LastName)),
		slog.String("middle_name", redact.Name(c.MiddleName)),
		slog.String("inn", redact.ID(c.INN)),
	)
}

// Format prints, for every verb, the masked view that
// [ClientInfo.LogValue] gives slog.
func (c ClientInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// ValidateClientSimpleResponse is the response of
// /api/v2/client/validate (the new endpoint, only the found flag).
type ValidateClientSimpleResponse struct {
	Found bool `json:"found"`
}

// DailyReportRequest is the body of /api/store/report.
type DailyReportRequest struct {
	Date string `json:"date"`
}

// DailyReportResponse is the response of /api/store/report.
type DailyReportResponse struct {
	Orders []ReportOrder `json:"orders"`
}

// ReportOrder is a single operation in the daily report.
type ReportOrder struct {
	OrderID            string  `json:"order_id"`
	InvoiceNumber      string  `json:"invoice_number"`
	OrderDate          string  `json:"order_date"`
	PayParts           int     `json:"pay_parts"`
	CommissionPercent  float64 `json:"commission_percent"` // % rate, not money
	TotalSum           Money   `json:"total_sum"`
	TransferredSum     Money   `json:"transferred_sum"`
	Commission         Money   `json:"commission"`
	OperationTimestamp string  `json:"operation_timestamp"`
	ODBContractNumber  string  `json:"odb_contract_number"`
}

// OrderDataRequest is the body of
// /api/order/(v2/)data/for/guarantee/letter and
// /api/order/guarantee/letter. OrderID is required. Invoice and each of
// its fields are optional.
type OrderDataRequest struct {
	OrderID string                   `json:"order_id"`
	Invoice *OrderDataRequestInvoice `json:"invoice,omitempty"`
}

// OrderDataRequestInvoice carries the invoice details added to the
// guarantee-letter request. Date, if present, must be YYYY-MM-DD.
type OrderDataRequestInvoice struct {
	Number string `json:"number,omitempty"`
	Date   string `json:"date,omitempty"`
}

// OrderData is the JSON response of
// /api/order/data/for/guarantee/letter (+v2), i.e. the structured
// data for client-side generation of the guarantee letter.
type OrderData struct {
	Header    Header    `json:"header"`
	Expansion Expansion `json:"expansion"`
}

// Header is the header of the guarantee letter.
type Header struct {
	RequestID        string `json:"request_id"`
	AnswerDatetime   string `json:"answer_datetime,omitempty"`
	FromOrganization string `json:"from_organization,omitempty"`
	OrganizationID   string `json:"organization_id,omitempty"`
	ContractNumber   string `json:"contract_number,omitempty"`
	ContractDate     string `json:"contract_date,omitempty"`
}

// Expansion is the main block of the guarantee letter.
type Expansion struct {
	Customer           *Customer `json:"customer,omitempty"`
	Invoice            *Invoice  `json:"invoice,omitempty"`
	PaymentDestination *Payment  `json:"payment_destination,omitempty"`
	Bank               *Bank     `json:"bank,omitempty"`
	Sign               string    `json:"sign,omitempty"`
	Stamp              string    `json:"stamp,omitempty"`
}

// Customer is the client in the guarantee letter.
type Customer struct {
	FirstName  string           `json:"first_name,omitempty"`
	LastName   string           `json:"last_name,omitempty"`
	MiddleName string           `json:"middle_name,omitempty"`
	INN        string           `json:"inn,omitempty"`
	Document   *ClientDocuments `json:"document,omitempty"`
}

// ClientDocuments holds the full set of client document types; in
// practice only one of them is populated.
type ClientDocuments struct {
	Passport              *PassportOrResidencePermitDocument `json:"passport,omitempty"`
	IDCard                *IDCardDocument                    `json:"id_card,omitempty"`
	ResidencePermit       *PassportOrResidencePermitDocument `json:"residence_permit,omitempty"`
	InternationalPassport *InternationalPassport             `json:"international_passport,omitempty"`
}

// PassportOrResidencePermitDocument is a passport or residence
// permit.
type PassportOrResidencePermitDocument struct {
	Number      string `json:"number,omitempty"`
	Issued      string `json:"issued,omitempty"`
	DateOfIssue string `json:"date_of_issue,omitempty"`
	Series      string `json:"series,omitempty"`
}

// IDCardDocument is an ID card (the modern passport format).
type IDCardDocument struct {
	Number         string `json:"number,omitempty"`
	Issued         string `json:"issued,omitempty"`
	DateOfIssue    string `json:"date_of_issue,omitempty"`
	ValidUntil     string `json:"valid_until,omitempty"`
	RegistryNumber string `json:"registry_number,omitempty"`
}

// InternationalPassport is an international (foreign-travel)
// passport.
type InternationalPassport struct {
	Number      string `json:"number,omitempty"`
	DateOfIssue string `json:"date_of_issue,omitempty"`
	Series      string `json:"series,omitempty"`
	ValidUntil  string `json:"valid_until,omitempty"`
}

// Invoice is the invoice in the guarantee letter.
type Invoice struct {
	InvoiceNumber string `json:"invoice_number,omitempty"`
	InvoiceDate   string `json:"invoice_date,omitempty"`
	InvoiceAmount Money  `json:"invoice_amount,omitempty"`
	// InvoiceAmountRaw is invoice_amount exactly as the response
	// carried it (number text, or the contents of a string), which
	// [OrderData.SignedString] needs: the bank signs amounts "as in
	// the response", and [Money] re-formats them. Filled only by
	// decoding; never sent.
	//
	// It is kept also when it is not an exact amount of hryvnias and
	// kopecks (3500.005, or a string that is no number). InvoiceAmount is
	// then zero, so an InvoiceAmount of zero next to a text other than a
	// zero means that the amount could not be read, not that it is 0.
	InvoiceAmountRaw string `json:"-"`
}

// Payment holds the recipient's payment details.
type Payment struct {
	DestID       string `json:"dest_id,omitempty"`
	DestName     string `json:"dest_name,omitempty"`
	DestMFO      string `json:"dest_mfo,omitempty"`
	DestBankName string `json:"dest_bank_name,omitempty"`
	DestAccNo    string `json:"dest_acc_number,omitempty"`
}

// Bank holds the creditor-bank information.
type Bank struct {
	Agreement         string `json:"agreement,omitempty"`
	AgreementDate     string `json:"agreement_date,omitempty"`
	CreditAmount      Money  `json:"credit_amount,omitempty"`
	CustomerPayAmount Money  `json:"customer_pay_amount,omitempty"`
	ProductTypes      string `json:"product_types,omitempty"`
	BankID            string `json:"bank_id,omitempty"`
	BankName          string `json:"bank_name,omitempty"`
	BankExecutive     string `json:"bank_executive,omitempty"`
	// AvailablePartsCount is an integer in the schema, but the
	// documented XML example quotes it ("7"); decoding accepts both.
	AvailablePartsCount int    `json:"available_parts_count,omitempty"`
	CreditProduct       string `json:"credit_product,omitempty"`

	// CreditAmountRaw and CustomerPayAmountRaw hold credit_amount and
	// customer_pay_amount exactly as the response carried them, for
	// [OrderData.SignedString]; see [Invoice.InvoiceAmountRaw]. Filled
	// only by decoding; never sent.
	CreditAmountRaw      string `json:"-"`
	CustomerPayAmountRaw string `json:"-"`
}
