package openbanking_test

import (
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

func TestMaskedView(t *testing.T) {
	link := func(name string) *openbanking.Href {
		return &openbanking.Href{Href: "https://sca.example/MARK" + name + "?id=MARK" + name}
	}
	masktest.Run(t, []masktest.Case{
		{V: openbanking.AuthorisationLinks{SCARedirect: link("redirect")},
			Want: "{scaRedirectSet:true scaStatusLinkSet:false}"},
		{V: openbanking.AuthorisationLinks{SCAStatus: link("status")},
			Want: "{scaRedirectSet:false scaStatusLinkSet:true}"},
		{V: openbanking.ConsentLinks{StartAuthorisation: link("start")}, Want: "{startAuthorisationSet:true}"},
		{V: openbanking.PaymentLinks{StartAuthorisation: link("start")}, Want: "{startAuthorisationSet:true}"},
		{V: openbanking.AccountReportLinks{First: link("first")}, Want: "{firstSet:true nextSet:false}"},
		{V: openbanking.AccountReportLinks{Next: link("next")}, Want: "{firstSet:false nextSet:true}"},
		{V: openbanking.CreateConsentResponse{
			ConsentID: "consent-1", ConsentStatus: openbanking.ConsentReceived,
			Links: openbanking.ConsentLinks{StartAuthorisation: link("start")},
		}, Want: "{consentId:consent-1 consentStatus:received startAuthorisationSet:true locationSet:false}"},
		{V: openbanking.CreatePaymentResponse{
			TransactionStatus: openbanking.StatusReceived, PaymentID: "payment-1",
			Links: openbanking.PaymentLinks{StartAuthorisation: link("start")},
		}, Want: "{transactionStatus:RCVD paymentId:payment-1 startAuthorisationSet:true scaApproach:}"},
		{V: openbanking.CardTransactionDetails{
			TransactionDateTime: time.Date(2026, 12, 24, 10, 30, 0, 0, time.UTC), TradeName: "MARKtrade",
			MerchantCategoryCode: "5411",
		}, Want: "{transactionDateTime:2026-12-24 10:30:00 +0000 UTC tradeNameSet:true merchantCategoryCode:5411}"},
		{V: openbanking.CardTransactionDetails{TradeName: "MARKtrade"}, Want: "{tradeNameSet:true merchantCategoryCode:}"},
		{V: openbanking.CertificateStatusResponse{
			Status: openbanking.CertRejected, Certificate: "MARKcertificate", RejectReason: "MARKreason",
		}, Want: "{status:rejected certificateSet:true rejectReasonSet:true}"},
		// Masked before #464.
		{V: openbanking.Party{Name: "ТMARKparty"}, Want: "{name:Т***}"},
		{V: openbanking.StartAuthorisationResponse{
			AuthorisationID: "MARKauth", SCAStatus: openbanking.SCAStarted,
			Links: openbanking.AuthorisationLinks{SCARedirect: link("redirect")},
		}, Want: "{authorisationIdSet:true scaStatus:started scaRedirectSet:true scaStatusLinkSet:false scaApproach: locationSet:false}"},
	})
}
