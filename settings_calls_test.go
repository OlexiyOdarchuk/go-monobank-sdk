package monobank_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func on[C any](call func(context.Context, *C) error) func(context.Context, any) error {
	return func(ctx context.Context, c any) error { return call(ctx, c.(*C)) } //nolint:forcetypeassert // the key names the package
}

// explicitCalls are the methods whose arguments have rules that one string
// for every field does not meet.
func explicitCalls(t *testing.T) map[string]func(context.Context, any) error {
	t.Helper()
	const (
		uuid = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
		iban = "UA413220010000026206347644036"
	)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	csr := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
	logo := []byte("\x89PNG\r\n\x1a\n")
	psu := openbanking.InitiationOptions{PSU: openbanking.PSU{IPAddress: "8.8.8.8"}, TPPRedirectURI: "https://example.com/done"}
	read := openbanking.AccountOptions{ConsentID: "c1"}
	recipients := business.SalaryRecipients{{
		INN: "3262002039", IBAN: iban, FullName: "Тест", Amount: 100,
	}}

	return map[string]func(context.Context, any) error{
		"acquiring.CreateInvoice": on(func(ctx context.Context, c *acquiring.Client) error {
			return fails(c.CreateInvoice(ctx, &acquiring.CreateInvoiceRequest{Amount: 100}))
		}),
		"acquiring.PaymentDirect": on(func(ctx context.Context, c *acquiring.Client) error {
			return fails(c.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{Amount: 100, CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"}}))
		}),
		"acquiring.WalletPayment": on(func(ctx context.Context, c *acquiring.Client) error {
			return fails(c.WalletPayment(ctx, &acquiring.WalletPaymentRequest{Amount: 100, Currency: currency.UAH, CardToken: "t", InitiationKind: acquiring.InitMerchant}))
		}),
		"acquiring.POSTransactionCancel": on(func(ctx context.Context, c *acquiring.Client) error {
			return c.POSTransactionCancel(ctx, &acquiring.POSTransactionCancelRequest{RRN: "a", Amount: 100})
		}),
		"acquiring.POSTransactionCancelWithResponse": on(func(ctx context.Context, c *acquiring.Client) error {
			return fails(c.POSTransactionCancelWithResponse(ctx, &acquiring.POSTransactionCancelRequest{RRN: "a", Amount: 100}))
		}),
		"acquiring.SubscriptionCreate": on(func(ctx context.Context, c *acquiring.Client) error {
			return fails(c.SubscriptionCreate(ctx, &acquiring.SubscriptionCreateRequest{Amount: 100, Interval: "1m"}))
		}),
		"acquiring.SubscriptionEdit": on(func(ctx context.Context, c *acquiring.Client) error {
			return c.SubscriptionEdit(ctx, &acquiring.SubscriptionEditRequest{SubscriptionID: "a1", Action: acquiring.SubscriptionCancel})
		}),
		"acquiring.SyncPayment": on(func(ctx context.Context, c *acquiring.Client) error {
			return fails(c.SyncPayment(ctx, &acquiring.SyncPaymentRequest{Amount: 100, Currency: currency.UAH, ApplePay: &acquiring.ApplePayPayload{Token: "a", Exp: "0642"}}))
		}),
		"business.CreateSalaryRegistry": on(func(ctx context.Context, c *business.Client) error {
			return fails(c.CreateSalaryRegistry(ctx, uuid, &business.CreateSalaryRegistryRequest{RegistryName: "a", SenderIBAN: iban, SalaryRegistryType: "salary", From: "2026-01-01", To: "2026-01-31", Recipients: recipients}))
		}),
		"business.SubmitSalaryRegistryBatch": on(func(ctx context.Context, c *business.Client) error {
			return fails(c.SubmitSalaryRegistryBatch(ctx, uuid, &business.SubmitSalaryRegistryBatchRequest{RegistryReference: "r", RegistryName: "a", SenderIBAN: iban, SalaryRegistryType: "salary", From: "2026-01-01", To: "2026-01-31", Recipients: recipients}))
		}),
		"business.PreparePayment": on(func(ctx context.Context, c *business.Client) error {
			return fails(c.PreparePayment(ctx, uuid, &business.PaymentRequest{
				SenderIBAN: iban, Receiver: business.PaymentReceiver{IBAN: iban, EDRPOU: "12345678", Name: "ТОВ"},
				Destination: "оплата за послуги", Amount: 100, Currency: "980",
			}))
		}),
		"business.Account": on(func(ctx context.Context, c *business.Client) error { return fails(c.Account(ctx, iban)) }),
		"business.AccountBalances": on(func(ctx context.Context, c *business.Client) error {
			return fails(c.AccountBalances(ctx, iban, "2026-01-01", "2026-01-31"))
		}),
		"business.Statement": on(func(ctx context.Context, c *business.Client) error {
			return fails(c.Statement(ctx, iban, time.Unix(1, 0), time.Unix(2, 0), "", 0))
		}),
		"business.StatementAll": on(func(ctx context.Context, c *business.Client) error {
			for _, err := range c.StatementAll(ctx, iban, time.Unix(1, 0), time.Unix(2, 0), 0) {
				return err
			}

			return nil
		}),
		"business.CreateContact": on(func(ctx context.Context, c *business.Client) error {
			return c.CreateContact(ctx, &business.CreateContactRequest{INN: "3262002039", IBAN: iban})
		}),
		"business.SaveWebhook": on(func(ctx context.Context, c *business.Client) error {
			return c.SaveWebhook(ctx, &business.WebhookRequest{
				Login: "l", TokenSecret: "a", SigningSecret: "b", TokenURL: "https://example.org/a", HookURL: "https://example.org/h",
			})
		}),
		"business.SearchSalaryRegistryRecipients": on(func(ctx context.Context, c *business.Client) error {
			return fails(c.SearchSalaryRegistryRecipients(ctx, &business.SearchSalaryRegistryRecipientRequest{RegistryID: uuid, INN: "3262002039"}))
		}),
		"business.UploadPayslips": on(func(ctx context.Context, c *business.Client) error {
			return fails(c.UploadPayslips(ctx, &business.BatchPayslipRequest{Period: "2026-01", Employees: business.BatchEmployees{{
				Identification: "3262002039", Attributes: business.BatchAttributes{{AttributeName: "a", Value: "1", SortOrder: 1}},
			}}}))
		}),
		"corporate.AuthWithOptions": on(func(ctx context.Context, c *corporate.Client) error {
			return fails(c.AuthWithOptions(ctx, "", corporate.AuthOptions{}))
		}),
		"corporate.SignatureCreate": on(func(ctx context.Context, c *corporate.Client) error {
			return fails(c.SignatureCreate(ctx, &corporate.SignatureCreateRequest{Documents: []corporate.Document{{
				Name: "a.pdf", Type: "pdf", Hash: strings.Repeat("ab", 32), HashType: corporate.HashDstu256,
			}}}))
		}),
		"corporate.Register": on(func(ctx context.Context, c *corporate.Client) error {
			return fails(c.Register(ctx, &corporate.RegistrationRequest{Pubkey: []byte("k"), Name: "n", Description: "d", ContactPerson: "p", Phone: "380000000000", Email: "e", Logo: logo}))
		}),
		"corporate.UpdateCompany": on(func(ctx context.Context, c *corporate.Client) error {
			return fails(c.UpdateCompany(ctx, &corporate.UpdateCompanyRequest{Logo: logo}))
		}),
		"openbanking.Accounts": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.Accounts(ctx, openbanking.AccountsOptions{AccountOptions: read}))
		}),
		"openbanking.Balances": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.Balances(ctx, "a1", read))
		}),
		"openbanking.Transactions": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.Transactions(ctx, "a1", openbanking.TransactionsOptions{AccountOptions: read, BookingStatus: "booked"}))
		}),
		"openbanking.TransactionsAll": on(func(ctx context.Context, c *openbanking.Client) error {
			for _, err := range c.TransactionsAll(ctx, "a1", openbanking.TransactionsOptions{AccountOptions: read, BookingStatus: "booked"}) {
				return err
			}

			return nil
		}),
		"openbanking.CreateConsent": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.CreateConsent(ctx, &openbanking.CreateConsentRequest{
				Access: openbanking.AccountAccess{Cards: []openbanking.AccountAccessRights{{
					Account: openbanking.Account{IBAN: iban, Currency: "UAH"}, Rights: []openbanking.AccessRight{openbanking.AccessBalances},
				}}},
				ConsentType: openbanking.ConsentDetailed, FrequencyPerDay: 4,
				ValidTo: openbanking.NewDate(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)),
			}, psu))
		}),
		"openbanking.CreatePayment": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.CreatePayment(ctx, openbanking.CreditTransfers, &openbanking.CreatePaymentRequest{
				InstructedAmount:                  openbanking.Amount{Currency: "UAH", Value: "1.00"},
				CreditorAccount:                   openbanking.PaymentAccountReference{IBAN: "UA173220010000026002700000121", Currency: "UAH"},
				Creditor:                          openbanking.Creditor{Name: "ТОВ", CreditorID: "12345678", CreditorIDType: openbanking.CreditorUSRC},
				DebtorAccount:                     openbanking.PaymentAccountReference{IBAN: iban, Currency: "UAH"},
				RemittanceInformationUnstructured: []string{"оплата"},
			}, psu))
		}),
		"openbanking.StartPaymentAuthorisation": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.StartPaymentAuthorisation(ctx, openbanking.CreditTransfers, "p1", openbanking.AuthorisationOptions{}))
		}),
		"openbanking.RequestTestCertificate": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.RequestTestCertificate(ctx, &openbanking.CertificateRequest{
				CSRPEM: csr, EDRPOU: "12345678", Organization: "o", ContactPerson: "p", Phone: "1", Email: "e", Description: "d",
			}))
		}),
		"openbanking.TestCertificateStatus": on(func(ctx context.Context, c *openbanking.Client) error {
			return fails(c.TestCertificateStatus(ctx, csr))
		}),
		"personal.CreatePayment": on(func(ctx context.Context, c *personal.Client) error {
			return fails(c.CreatePayment(ctx, personal.PaymentCreateRequest{
				ExternalID: "order", Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: "0500000000"},
				Amount: money.New(15000, currency.UAH), Purpose: "purpose", CallbackURL: "https://example.test/callback",
			}))
		}),
		"personal.SetWebHookWithFilter": on(func(ctx context.Context, c *personal.Client) error {
			return c.SetWebHookWithFilter(ctx, "https://example.com/hook", []byte(`{}`))
		}),
	}
}
