package acquiring_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// maskCase is a value whose every hidden field carries a marker of its
// own (MARK and the field's name), so that a failure names the field,
// and the only text it may print as.
type maskCase struct {
	v    any
	want string
}

func uahMoney(minor int64) money.Money { return money.New(minor, currency.UAH) }

const markURL = "https://pay.example:8443/MARK"

func maskCases() []maskCase {
	discounts := []acquiring.Adjustment{{Type: acquiring.AdjustmentDiscount, Mode: acquiring.AdjustmentPercent, Value: 10, Tax: []int{1}}}
	order := acquiring.MerchantPaymInfo{
		Reference: "MARKreference", Destination: "MARKdestination", Comment: "MARKcomment",
		CustomerEmails: []string{"MARKemail@MARK.example", "MARKemail2@MARK.example"},
		Discounts:      discounts,
		BasketOrder:    []acquiring.BasketItem{{Name: "MARKitem"}},
		Metadata:       map[string]string{"MARKkey": "MARKvalue"},
	}
	line := acquiring.BasketItem{
		Name: "MARKname", Qty: 2, Sum: 4200, Total: 8400, Icon: markURL + "icon", Unit: "pcs", Code: "sku-1",
		Barcode: "bar-1", Header: "MARKheader", Footer: "MARKfooter", Tax: []int{7}, UKTZED: "uk-1",
		Discounts: discounts, SplitReceiverID: "split-1",
	}
	item := acquiring.CancelItem{
		Name: "MARKname", Qty: 2, Sum: 4200, Code: "sku-1", Barcode: "bar-1", Header: "MARKheader",
		Footer: "MARKfooter", Tax: []int{7}, UKTZED: "uk-1", SplitReceiverID: "split-1",
	}
	receiver := acquiring.SplitReceiver{SplitReceiverID: "split-1", OKPO: "MARKokpo", Name: "MARKname"}
	hooks := acquiring.SubscriptionWebHookURLs{ChargeURL: markURL + "charge", StatusURL: "myapp://MARKstatus"}
	payment := acquiring.PaymentInfo{
		MaskedPan: "MARKpan", ApprovalCode: "appr-1", RRN: "rrn-1", TranID: "tran-1", Terminal: "MT1", Bank: "Bank",
		PaymentSystem: acquiring.Visa, PaymentMethod: acquiring.MethodPAN, Fee: uahMoney(150), Country: "804", AgentFee: uahMoney(50),
	}
	const paymentView = "{maskedPan:*** approvalCode:appr-1 rrn:rrn-1 tranId:tran-1 terminal:MT1 bank:Bank " +
		"paymentSystem:visa paymentMethod:pan fee:1.50 UAH country:804 agentFee:0.50 UAH}"
	row := acquiring.StatementInvoice{
		InvoiceID: "inv-1", Status: acquiring.StatusSuccess, MaskedPan: "MARKpan", Date: "2026-12-24",
		PaymentScheme: acquiring.SchemeFull, Amount: uahMoney(4200), ProfitAmount: uahMoney(4100), AgentFee: uahMoney(50),
		Currency: currency.UAH, ApprovalCode: "appr-1", RRN: "rrn-1", Reference: "MARKreference", ShortQrID: "qr-1",
		Destination: "MARKdestination", CancelList: []acquiring.StatementRefund{{MaskedPan: "MARKrefund"}},
		SplitReceiverList: []acquiring.StatementSplitReceiver{{}, {}}, Metadata: map[string]string{"MARKkey": "MARKvalue"},
	}
	basket := acquiring.NewBasket().AddItem("MARKname", "sku-1", 2, 4200)
	badBasket := acquiring.NewBasket().AddItem("MARKname", "sku-1", -1, 4200)

	return []maskCase{
		{order, "{referenceSet:true destinationSet:true commentSet:true customerEmails:2 " +
			"discounts:[{DISCOUNT PERCENT 10 [1]}] basketOrder:1 metadata:1}"},
		{acquiring.SyncMerchantPaymInfo{Reference: "MARKreference", Destination: "MARKdestination"},
			"{referenceSet:true destinationSet:true}"},
		{line, "{nameSet:true qty:2 sum:4200 total:8400 iconSet:true unit:pcs code:sku-1 barcode:bar-1 headerSet:true " +
			"footerSet:true tax:[7] uktzed:uk-1 discounts:[{DISCOUNT PERCENT 10 [1]}] splitReceiverId:split-1}"},
		{item, "{nameSet:true qty:2 sum:4200 code:sku-1 barcode:bar-1 headerSet:true footerSet:true tax:[7] " +
			"uktzed:uk-1 splitReceiverId:split-1}"},
		{*basket, "{items:1 total:8400 errSet:false}"},
		{*badBasket, "{items:0 total:0 errSet:true}"},
		{acquiring.CreateInvoiceRequest{
			Amount: 4200, Currency: currency.UAH, MerchantPaymInfo: &order, RedirectURL: markURL + "redirect",
			SuccessURL: "https://ok.example/MARKsuccess", FailURL: "https://fail.example?MARKfail",
			WebHookURL: "https://hook.example/MARKhook", Validity: 3600, PaymentType: acquiring.PaymentHold, QrID: "qr-1",
			Code: "code-1", SaveCardData: &acquiring.SaveCardData{SaveCard: true, WalletID: "wallet-1"},
			AgentFeePercent: 1.5, TipsEmployeeID: "emp-1", DisplayType: acquiring.DisplayIframe, WithAppURL: true,
		}, "{amount:4200 ccy:UAH merchantPaymInfoSet:true redirectUrl:https://pay.example:8443/*** " +
			"successUrl:https://ok.example/*** failUrl:https://fail.example/*** webHookUrl:https://hook.example/*** " +
			"validity:3600 paymentType:hold qrId:qr-1 code:code-1 saveCardDataSet:true agentFeePercent:1.5 " +
			"tipsEmployeeId:emp-1 displayType:iframe withAppUrl:true}"},
		{acquiring.CreateInvoiceResponse{InvoiceID: "inv-1", PageURL: markURL + "page", AppURL: "https://app.example/MARKapp"},
			"{invoiceId:inv-1 pageUrl:https://pay.example:8443/*** appUrl:https://app.example/***}"},
		{payment, paymentView},
		{acquiring.InvoiceStatusResponse{
			InvoiceID: "inv-1", Status: acquiring.InvoiceSuccess, FailureReason: "reason", ErrCode: "59",
			Amount: uahMoney(4200), Currency: currency.UAH, FinalAmount: uahMoney(4100), CreatedDate: "c-1", ModifiedDate: "m-1",
			Reference: "MARKreference", Destination: "MARKdestination",
			CancelList: []acquiring.CancelOp{{ExtRef: "MARKextRef"}}, PaymentInfo: &payment,
			WalletData: &acquiring.WalletData{CardToken: "MARKtoken", WalletID: "wallet-1", Status: acquiring.WalletCreated},
		}, "{invoiceId:inv-1 status:success failureReason:reason errCode:59 amount:42.00 UAH finalAmount:41.00 UAH " +
			"createdDate:c-1 modifiedDate:m-1 referenceSet:true destinationSet:true cancelList:1 paymentInfo:" + paymentView +
			" walletData:{cardToken:*** walletId:wallet-1 status:created}}"},
		{acquiring.CancelOp{
			Status: acquiring.StatusSuccess, Amount: uahMoney(100), Currency: currency.UAH, CreatedDate: "c-1",
			ModifiedDate: "m-1", ApprovalCode: "appr-1", RRN: "rrn-1", ExtRef: "MARKextRef",
		}, "{status:success amount:1.00 UAH ccy:UAH createdDate:c-1 modifiedDate:m-1 approvalCode:appr-1 rrn:rrn-1 extRefSet:true}"},
		{acquiring.CancelRequest{InvoiceID: "inv-1", ExtRef: "MARKextRef", Amount: 100, Items: []acquiring.CancelItem{item}},
			"{invoiceId:inv-1 extRefSet:true amount:100 items:1}"},
		{acquiring.PartialCancelRequest{InvoiceID: "inv-1", ExtRef: "MARKextRef", Amount: 100, Items: []acquiring.CancelItem{item}},
			"{invoiceId:inv-1 extRefSet:true amount:100 items:1}"},
		{acquiring.FinalizeRequest{InvoiceID: "inv-1", Amount: 100, Items: []acquiring.CancelItem{item}},
			"{invoiceId:inv-1 amount:100 items:1}"},
		{acquiring.PartialFinalizeRequest{InvoiceID: "inv-1", Amount: 100, Items: []acquiring.CancelItem{item}},
			"{invoiceId:inv-1 amount:100 items:1}"},
		{acquiring.PaymentDirectResponse{
			InvoiceID: "inv-1", TDSUrl: markURL + "tds", Status: acquiring.StatusFailure, FailureReason: "reason", ErrCode: "59",
			Amount: uahMoney(4200), Currency: currency.UAH, CreatedDate: "c-1", ModifiedDate: "m-1",
		}, "{invoiceId:inv-1 tdsUrl:https://pay.example:8443/*** status:failure failureReason:reason errCode:59 amount:42.00 UAH " +
			"ccy:UAH createdDate:c-1 modifiedDate:m-1}"},
		{acquiring.FiscalCheck{
			ID: "check-1", Type: acquiring.FiscalSale, Status: acquiring.FiscalDone, StatusDescription: "desc",
			TaxURL: markURL + "tax", File: "MARKfile", FiscalizationSource: acquiring.SourceCheckbox, SplitReceiverID: "split-1",
		}, "{id:check-1 type:sale status:done statusDescription:desc taxUrl:https://pay.example:8443/*** fileSet:true " +
			"fiscalizationSource:checkbox splitReceiverId:split-1}"},
		{acquiring.FiscalChecksResponse{Checks: []acquiring.FiscalCheck{{File: "MARKfile"}}}, "{checks:1}"},
		{acquiring.ReceiptResponse{File: "MARKfile"}, "{fileSet:true}"},
		{acquiring.MerchantDetails{MerchantID: "merch-1", MerchantName: "MARKname", EDRPOU: "MARKedrpou"},
			"{merchantId:merch-1 merchantName:*** edrpou:***}"},
		{acquiring.Employee{ID: "emp-1", Name: "MARKname", ExtRef: "MARKextRef"}, "{id:emp-1 name:*** extRefSet:true}"},
		{acquiring.EmployeeList{List: []acquiring.Employee{{Name: "MARKname"}}}, "{list:1}"},
		{acquiring.Submerchant{Code: "code-1", EDRPOU: "MARKedrpou", IBAN: "MARKUA213223130000026007233566001", Owner: "MARKowner"},
			"{code:code-1 edrpou:*** iban:*** owner:***}"},
		{acquiring.Terminal{Code: "code-1", Name: "MARKname", Terminal: "MT1"}, "{code:code-1 name:*** terminal:MT1}"},
		{acquiring.TerminalListResponse{List: []acquiring.Terminal{{Name: "MARKname"}}}, "{list:1}"},
		{acquiring.SubmerchantList{List: []acquiring.Submerchant{{Owner: "MARKowner"}}}, "{list:1}"},
		{receiver, "{id:split-1 edrpou:*** name:***}"},
		{acquiring.SplitReceiverListResponse{List: []acquiring.SplitReceiver{receiver}}, "{list:1}"},
		{acquiring.SplitReceiverDetails{SplitReceiver: receiver, Status: acquiring.SplitReceiverActive, IBAN: "MARKUA213223130000026007233566001"},
			"{id:split-1 edrpou:*** name:*** status:active iban:***}"},
		{acquiring.QR{ShortQrID: "short-1", QrID: "qr-1", AmountType: "fix", PageURL: markURL + "page"},
			"{shortQrId:short-1 qrId:qr-1 amountType:fix pageUrl:https://pay.example:8443/***}"},
		{acquiring.QRList{List: []acquiring.QR{{PageURL: markURL}}}, "{list:1}"},
		{hooks, "{chargeUrl:https://pay.example:8443/*** statusUrl:myapp://***}"},
		{acquiring.SubscriptionCreateRequest{
			Amount: 4200, Currency: currency.UAH, RedirectURL: "https://ok.example/MARKredirect", WebHookURLs: &hooks,
			Interval: "1m", Validity: 3600,
		}, "{amount:4200 ccy:UAH redirectUrl:https://ok.example/*** " +
			"webHookUrls:{chargeUrl:https://pay.example:8443/*** statusUrl:myapp://***} interval:1m validity:3600}"},
		{acquiring.SubscriptionCreateResponse{SubscriptionID: "sub-1", PageURL: markURL + "page"},
			"{subscriptionId:sub-1 pageUrl:https://pay.example:8443/***}"},
		{row, "{invoiceId:inv-1 status:success maskedPan:*** date:2026-12-24 paymentScheme:full amount:42.00 UAH " +
			"profitAmount:41.00 UAH agentFee:0.50 UAH ccy:UAH approvalCode:appr-1 rrn:rrn-1 referenceSet:true shortQrId:qr-1 " +
			"destinationSet:true cancelList:1 splitReceiverList:2 metadata:1}"},
		{acquiring.StatementRefund{
			Amount: uahMoney(100), Currency: currency.UAH, Date: "2026-12-24", ApprovalCode: "appr-1", RRN: "rrn-1", MaskedPan: "MARKpan",
		}, "{amount:1.00 UAH ccy:UAH date:2026-12-24 approvalCode:appr-1 rrn:rrn-1 maskedPan:***}"},
		{acquiring.StatementResponse{List: []acquiring.StatementInvoice{row}}, "{list:1}"},
		{acquiring.Reconciliation{
			OnlyRemote: []acquiring.StatementInvoice{row}, OnlyLocal: []string{"inv-2", "inv-3"},
			Mismatches: []acquiring.Mismatch{{
				InvoiceID: "inv-4", Reason: "amount", LocalAmount: uahMoney(4200), RemoteAmount: uahMoney(4100),
				LocalStatus: acquiring.StatusSuccess, RemoteStatus: acquiring.StatusSuccess,
				LocalRefunded: uahMoney(0), RemoteRefunded: uahMoney(0),
			}},
		}, "{onlyRemote:[inv-1] onlyLocal:[inv-2 inv-3] mismatches:[{inv-4 amount 42.00 UAH 41.00 UAH success success 0.00 UAH 0.00 UAH}]}"},
		{acquiring.WalletCard{CardToken: "MARKtoken", MaskedPan: "MARKpan", Country: "804"},
			"{cardToken:*** maskedPan:*** country:804}"},
		{acquiring.WalletResponse{Wallet: []acquiring.WalletCard{{CardToken: "MARKtoken"}}}, "{wallet:1}"},
		{acquiring.T2PPaymentStatusResponse{
			Bank: "Bank", Terminal: "MT1", PaymentType: acquiring.T2PPurchase, Amount: uahMoney(4200), Currency: "UAH",
			Status: acquiring.T2PStatusRejected, InternalPaymentID: "int-1", ExternalPaymentID: "ext-1", TransactionID: "tran-1",
			MaskedPan: "MARKpan", CardMask: "visa", ApprovalCode: "appr-1", RRN: "rrn-1", DataTime: "d-1", ResponseCode: "59",
			CountryCard: "804", ErrorMessage: "message",
		}, "{bank:Bank terminal:MT1 paymentType:purchase amount:42.00 UAH ccy:UAH status:rejected internalPaymentId:int-1 " +
			"externalPaymentId:ext-1 transactionId:tran-1 maskedPan:*** cardMask:visa approvalCode:appr-1 rrn:rrn-1 " +
			"dataTime:d-1 responseCode:59 countryCard:804 errorMessage:message}"},
		{acquiring.MonoPayKey{KeyID: "key-1", KeyValue: "public", KeyName: "MARKkeyName", ExpiresAt: "e-1"},
			"{keyId:key-1 keyValue:public keyNameSet:true expiresAt:e-1}"},
		{acquiring.MonoPayKeyImportRequest{KeyValue: "public", KeyName: "MARKkeyName", ExpiresAt: "e-1"},
			"{keyValue:public keyNameSet:true expiresAt:e-1}"},
		{acquiring.MonoPayKeyListResponse{Result: []acquiring.MonoPayKey{{KeyName: "MARKkeyName"}}}, "{result:1}"},
		// Types masked before #463.
		{acquiring.PaymentDirectRequest{
			Amount: 4200, Currency: currency.UAH, CardData: acquiring.CardData{PAN: "4111111111111111", Exp: "MARKexp", CVV: "MARKcvv"},
			MerchantPaymInfo: &order, WebHookURL: markURL + "hook", PaymentType: acquiring.PaymentDebit,
			SaveCardData: &acquiring.SaveCardData{SaveCard: true}, RedirectURL: "https://ok.example/MARKredirect",
			InitiationKind: acquiring.InitClient,
		}, "{amount:4200 ccy:UAH cardData:{pan:***1111 exp:*** cvv:***} merchantPaymInfoSet:true " +
			"webHookUrl:https://pay.example:8443/*** paymentType:debit saveCardDataSet:true " +
			"redirectUrl:https://ok.example/*** initiationKind:client}"},
		{acquiring.SyncPaymentRequest{
			Amount: 4200, Currency: currency.UAH, MerchantPaymInfo: &acquiring.SyncMerchantPaymInfo{Reference: "MARKreference"},
			ApplePay: &acquiring.ApplePayPayload{Token: "MARK111111111111", EciIndicator: "05"},
		}, "{amount:4200 ccy:UAH merchantPaymInfoSet:true applePay:{token:*** exp: eciIndicator:05 cryptogram:}}"},
		{acquiring.SyncPaymentRequest{
			Amount: 4200, Currency: currency.UAH,
			CardData: &acquiring.SyncCardData{PAN: "4111111111111111", Type: acquiring.FPAN, Exp: "MARKexp", EciIndicator: "05"},
		}, "{amount:4200 ccy:UAH merchantPaymInfoSet:false cardData:{pan:***1111 type:FPAN exp:*** cvv: eciIndicator:05 " +
			"cavv: tavv: dsTranId: tReqID: mit: sst:0 tid:}}"},
		{acquiring.SyncPaymentRequest{
			Amount: 4200, Currency: currency.UAH,
			GooglePay: &acquiring.GooglePayPayload{Token: "MARK111111111111", EciIndicator: "05"},
		}, "{amount:4200 ccy:UAH merchantPaymInfoSet:false googlePay:{token:*** exp: eciIndicator:05 cryptogram:}}"},
		{acquiring.WalletPaymentRequest{
			CardToken: "MARKtoken", Amount: 4200, Currency: currency.UAH, RedirectURL: "https://ok.example/MARKredirect",
			WebHookURL: markURL + "hook", InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: &order,
			PaymentType: acquiring.PaymentHold, GToken: "MARKgToken", AToken: "MARKaToken",
		}, "{cardToken:*** amount:4200 ccy:UAH redirectUrl:https://ok.example/*** webHookUrl:https://pay.example:8443/*** " +
			"initiationKind:merchant merchantPaymInfoSet:true paymentType:hold gToken:*** aToken:***}"},
		{acquiring.SubscriptionStatusResponse{
			SubscriptionID: "sub-1", Status: acquiring.SubscriptionActive, StartDate: "s-1", EndDate: "e-1", Amount: 4200,
			Currency: currency.UAH, Interval: "1m", NextChargeDate: "n-1", CancellationDesc: "desc",
			Summary: acquiring.SubscriptionSummary{TotalPaid: 2, TotalFailed: 1},
			WalletData: acquiring.SubscriptionWalletData{
				CardToken: "MARKtoken", WalletID: "wallet-1", Status: acquiring.WalletCreated, FailureDescription: "fail",
			},
		}, "{subscriptionId:sub-1 status:active startDate:s-1 endDate:e-1 amount:4200 ccy:UAH interval:1m nextChargeDate:n-1 " +
			"cancellationDesc:desc totalPaid:2 totalFailed:1 walletData:{cardToken:*** walletId:wallet-1 status:created " +
			"failureDescription:fail}}"},
		{acquiring.CardData{PAN: "4111111111111111", Exp: "MARKexp", CVV: "MARKcvv"}, "{pan:***1111 exp:*** cvv:***}"},
		{acquiring.SyncCardData{
			PAN: "4111111111111111", Type: acquiring.FPAN, Exp: "MARKexp", CVV: "MARKcvv", EciIndicator: "05",
			Cavv: "MARKcavv", Tavv: "MARKtavv", DsTranID: "ds-1", TReqID: "treq-1", Mit: "mit-1", Sst: 1, Tid: "tid-1",
		}, "{pan:***1111 type:FPAN exp:*** cvv:*** eciIndicator:05 cavv:*** tavv:*** dsTranId:ds-1 tReqID:treq-1 " +
			"mit:mit-1 sst:1 tid:tid-1}"},
		{acquiring.ApplePayPayload{Token: "MARK111111111111", Exp: "MARKexp", EciIndicator: "05", Cryptogram: "MARKcrypto"},
			"{token:*** exp:*** eciIndicator:05 cryptogram:***}"},
		{acquiring.GooglePayPayload{Token: "MARK111111111111", Exp: "MARKexp", EciIndicator: "05", Cryptogram: "MARKcrypto"},
			"{token:*** exp:*** eciIndicator:05 cryptogram:***}"},
	}
}

var maskVerbs = []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"}

// pointerTo returns a pointer to a copy of v.
func pointerTo(v any) any {
	p := reflect.New(reflect.TypeOf(v))
	p.Elem().Set(reflect.ValueOf(v))

	return p.Interface()
}

func slogText(v any) string {
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "v", v)

	return buf.String()
}

func slogJSON(v any) string {
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", "v", v)

	return buf.String()
}

func TestMaskedView(t *testing.T) {
	for i, tc := range maskCases() {
		t.Run(fmt.Sprintf("%d %T", i, tc.v), func(t *testing.T) {
			for _, v := range []any{tc.v, pointerTo(tc.v)} {
				for _, verb := range maskVerbs {
					assert.Equal(t, tc.want, fmt.Sprintf(verb, v), "%T %s", v, verb)
				}
				lv, ok := v.(slog.LogValuer)
				require.True(t, ok, "%T has no LogValue", v)
				require.Equal(t, slog.KindGroup, lv.LogValue().Kind())

				text, js := slogText(v), slogJSON(v)
				assert.NotContains(t, text, "MARK", "%T", v)
				assert.NotContains(t, js, "MARK", "%T", v)
				// Every attribute of the group reaches both handlers.
				var rec struct{ V map[string]any }
				require.NoError(t, json.Unmarshal([]byte(js), &rec))
				for _, a := range lv.LogValue().Group() {
					assert.Contains(t, text, "v."+a.Key, "%T", v)
					assert.Contains(t, rec.V, a.Key, "%T", v)
				}
			}
		})
	}
}

// A value nested in another type is masked too. The JSON handler is
// left out: it encodes such a value by its JSON, which is not masked.
func TestNestedMaskedView(t *testing.T) {
	for i, tc := range maskCases() {
		t.Run(fmt.Sprintf("%d %T", i, tc.v), func(t *testing.T) {
			for _, v := range []any{tc.v, pointerTo(tc.v)} {
				typ, val := reflect.TypeOf(v), reflect.ValueOf(v)
				slice := reflect.MakeSlice(reflect.SliceOf(typ), 0, 1)
				slice = reflect.Append(slice, val)
				dict := reflect.MakeMap(reflect.MapOf(reflect.TypeOf(""), typ))
				dict.SetMapIndex(reflect.ValueOf("k"), val)
				outer := reflect.New(reflect.StructOf([]reflect.StructField{{Name: "V", Type: typ}}))
				outer.Elem().Field(0).Set(val)

				values := []any{struct{ V any }{v}}
				if typ.Kind() != reflect.Pointer {
					// fmt prints a nested pointer as an address.
					values = append(values, slice.Interface(), dict.Interface(), outer.Interface(), outer.Elem().Interface())
				}
				for _, n := range values {
					for _, verb := range maskVerbs {
						out := fmt.Sprintf(verb, n)
						assert.Contains(t, out, tc.want, "%T %s", n, verb)
						assert.NotContains(t, out, "MARK", "%T %s", n, verb)
					}
					assert.NotContains(t, slogText(n), "MARK", "%T", n)
				}
				for _, n := range []any{slice.Interface(), dict.Interface(), outer.Interface()} {
					for _, verb := range maskVerbs {
						assert.NotContains(t, fmt.Sprintf(verb, n), "MARK", "%T %s", n, verb)
					}
					assert.NotContains(t, slogText(n), "MARK", "%T", n)
				}
			}
		})
	}
}

// A zero value shows no mask and no flag, so a missing field differs
// from a hidden one. fmt prints a nil pointer as <nil>;
// slog recovers the panic of a value method called on it.
func TestMaskedViewOfZeroAndNil(t *testing.T) {
	for _, tc := range maskCases() {
		zero := reflect.Zero(reflect.TypeOf(tc.v)).Interface()
		out := fmt.Sprintf("%+v", zero)
		assert.NotContains(t, out, "***", "%T", zero)
		assert.NotContains(t, out, "Set:true", "%T", zero)

		null := reflect.Zero(reflect.PointerTo(reflect.TypeOf(tc.v))).Interface()
		assert.NotPanics(t, func() {
			for _, verb := range maskVerbs {
				assert.Equal(t, "<nil>", strings.Trim(fmt.Sprintf(verb, null), "%!vsqdx()"), "%T %s", null, verb)
			}
			_, _ = slogText(null), slogJSON(null)
		})
	}
}

// JSON is the wire format: every hidden value is still in it, and no
// type gained a method that encoding/json would call.
func TestMaskedTypesJSONIsNotMasked(t *testing.T) {
	for _, tc := range maskCases() {
		_, isMarshaler := tc.v.(json.Marshaler)
		assert.False(t, isMarshaler, "%T", tc.v)
		b, err := json.Marshal(tc.v)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "***", "%T", tc.v)
		if _, isBasket := tc.v.(acquiring.Basket); !isBasket { // it has no exported fields
			assert.Contains(t, string(b), "MARK", "%T", tc.v)
		}
	}

	b, err := json.Marshal(acquiring.MerchantPaymInfo{
		Reference: "r", Destination: "d", Comment: "c", CustomerEmails: []string{"a@b.example"},
		BasketOrder: []acquiring.BasketItem{{Name: "n", Qty: 1, Sum: 100, Code: "s"}}, Metadata: map[string]string{"k": "v"},
	})
	require.NoError(t, err)
	assert.Equal(t, `{"reference":"r","destination":"d","comment":"c","customerEmails":["a@b.example"],`+
		`"basketOrder":[{"name":"n","qty":1,"sum":100,"code":"s"}],"metadata":{"k":"v"}}`, string(b))
}
