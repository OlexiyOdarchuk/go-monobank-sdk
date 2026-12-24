package installment_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
)

func TestMaskedView(t *testing.T) {
	product := installment.Product{Name: "MARKname", Count: 2, Sum: installment.Money{Kopecks: 4200}}
	merchant := installment.FinancialCompanyMerchantInfo{
		StoreName: "MARKstore", EDRPOUCode: "MARKedrpou", IBANAccount: "UAMARK130000026007233566001",
	}
	bank := installment.Bank{
		Agreement: "agr-1", AgreementDate: "a-1", CreditAmount: installment.Money{Kopecks: 350000},
		CustomerPayAmount: installment.Money{Kopecks: 100}, ProductTypes: "payment_installments", BankID: "21133352",
		BankName: "Bank", BankExecutive: "ПMARKexecutive", AvailablePartsCount: 7, CreditProduct: "cp-1",
		CreditAmountRaw: "3500.00", CustomerPayAmountRaw: "1.00",
	}
	masktest.Run(t, []masktest.Case{
		{V: product, Want: "{name_set:true count:2 sum:42.00}"},
		{V: installment.CreateQRCartRequest{
			QRID: "qr-1", StoreOrderID: "order-1", Products: []installment.Product{product, product},
			ResultCallback: "https://user:MARKpass@shop.example:8443/MARKpath?a=MARKquery",
		}, Want: "{qr_id:qr-1 store_order_id:order-1 products:2 result_callback:https://shop.example:8443/***}"},
		{V: merchant, Want: "{store_name_set:true edrpou_code:*** iban_account:UA***6001}"},
		{V: bank, Want: "{agreement:agr-1 agreement_date:a-1 credit_amount:3500.00 customer_pay_amount:1.00 " +
			"product_types:payment_installments bank_id:21133352 bank_name:Bank bank_executive:П************* " +
			"available_parts_count:7 credit_product:cp-1}"},
		// Types that were masked before #464.
		{V: installment.ValidateClientRequest{Phone: "+380MARK67"}, Want: "{phone:***}"},
		{V: installment.CreateAdditionalParams{SellerPhone: "+380MARK67", NDS: &installment.Money{Kopecks: 1}},
			Want: "{seller_phone:*** nds_set:true ext_initial_sum_set:false}"},
		{V: installment.CreateOrderRequest{
			StoreOrderID: "order-1", ClientPhone: "+380MARK67", TotalSum: installment.Money{Kopecks: 4200},
			Invoice:  installment.CreateOrderInvoice{Number: "inv-1", Source: installment.SourceStore},
			Products: []installment.Product{product}, ResultCallback: "https://shop.example/MARKpath",
			FinancialCompanyMerchantInfo: &merchant,
		}, Want: "{store_order_id:order-1 client_phone:*** total_sum:42.00 invoice_number:inv-1 invoice_source:STORE " +
			"available_programs:0 products:1 result_callback:https://shop.example/*** " +
			"financial_company_merchant_info_set:true}"},
	})
}

// A card mask keeps its last four characters only when it is long enough
// to hide something, and is never cut inside a character.
func TestOrderShortInfoCardMask(t *testing.T) {
	for _, c := range []struct{ card, want string }{
		{"", ""},
		{"414141**4141", "****4141"},
		{"1234567", "****4567"},
		{"123456", "****"},
		{"1234", "****"},
		{"414141**41€", "****"},
	} {
		assert.Contains(t, fmt.Sprint(installment.OrderShortInfo{MaskedCard: c.card}), " maskedCard:"+c.want+" iban:", c.card)
	}
}

func TestClientMasksBaseURL(t *testing.T) {
	for _, c := range []struct{ base, want string }{
		{"https://MARKuser:MARKpass@proxy.example:8443/MARKpath", "https://proxy.example:8443/***"},
		{"https://MARKuser@proxy.example", "https://proxy.example"},
		{installment.BaseURLProduction, installment.BaseURLProduction},
	} {
		cli, err := installment.New("store-1", "MARKsecret", installment.WithBaseURL(c.base))
		require.NoError(t, err)
		want := "{storeID:store-1 secret:*** baseURL:" + c.want + "}"
		for _, verb := range fmtVerbs {
			assert.Equal(t, want, fmt.Sprintf(verb, cli), verb)
		}
		assert.Equal(t, want, cli.String())
		assert.NotContains(t, printedAll(cli), "MARK")
	}
}
