package site_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

// region: client
// newTPP makes a client that shows the bank your QWAC certificate. For real
// customers leave WithBaseURL out.
func newTPP(certPEM, keyPEM []byte) (*openbanking.Client, error) {
	return openbanking.NewMTLS(
		openbanking.MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM},
		monobank.WithBaseURL(openbanking.BaseURLStage),
	)
}

// endregion

// region: consent
// askConsent asks a customer to let you read one account for three months. It
// returns the consent id, to store, and the link to send the customer to. A
// company confirms in its own app, and the link is then empty.
func askConsent(ctx context.Context, tpp *openbanking.Client, iban, customerIP string) (id, link string, err error) {
	consent, err := tpp.CreateConsent(ctx, &openbanking.CreateConsentRequest{
		Access: openbanking.AccountAccess{Cards: []openbanking.AccountAccessRights{{
			Account: openbanking.Account{IBAN: iban, Currency: "UAH"},
			Rights:  []openbanking.AccessRight{openbanking.AccessBalances, openbanking.AccessTransactions},
		}}},
		ConsentType:        openbanking.ConsentDetailed,
		RecurringIndicator: true, // read more than once
		ValidTo:            openbanking.NewDate(time.Now().AddDate(0, 3, 0)),
		FrequencyPerDay:    4,
	}, openbanking.InitiationOptions{
		PSU:            openbanking.PSU{IPAddress: customerIP},
		TPPRedirectURI: "https://app.example/consent-done",
	})
	if err != nil {
		return "", "", err
	}
	started, err := tpp.StartConsentAuthorisation(ctx, consent.ConsentID)
	if err != nil {
		return consent.ConsentID, "", err
	}
	if started.Links.SCARedirect != nil {
		link = started.Links.SCARedirect.Href
	}
	return consent.ConsentID, link, nil
}

// waitForConsent asks every 5 seconds until the customer has answered.
func waitForConsent(ctx context.Context, tpp *openbanking.Client, id string) error {
	for {
		status, err := tpp.ConsentStatus(ctx, id)
		if err != nil {
			return err
		}
		if status.ConsentStatus.IsValid() {
			return nil
		}
		if status.ConsentStatus.IsFinal() {
			return fmt.Errorf("no consent: %s", status.ConsentStatus)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// endregion

// region: accounts
// accounts reads the accounts of the consent together with their balances.
func accounts(ctx context.Context, tpp *openbanking.Client, consentID string) (openbanking.AccountList, error) {
	return tpp.Accounts(ctx, openbanking.AccountsOptions{
		AccountOptions: openbanking.AccountOptions{ConsentID: consentID},
		WithBalance:    true,
	})
}

// endregion

// region: payment
// startPayment registers a payment and asks the customer to confirm it. No
// money moves before that. Store the payment id: the state is read by it.
func startPayment(ctx context.Context, tpp *openbanking.Client, from, to, customerIP string) (id, link string, err error) {
	payment, err := tpp.CreatePayment(ctx, openbanking.CreditTransfers, &openbanking.CreatePaymentRequest{
		InstructedAmount: openbanking.Amount{Currency: "UAH", Value: "100.02"},
		DebtorAccount:    openbanking.PaymentAccountReference{IBAN: from},
		CreditorAccount:  openbanking.PaymentAccountReference{IBAN: to},
		Creditor: openbanking.Creditor{
			Name:           "Example LLC",
			CreditorID:     "12345678",
			CreditorIDType: openbanking.CreditorUSRC,
		},
		RemittanceInformationUnstructured: []string{"Invoice 42"},
	}, openbanking.InitiationOptions{
		PSU:            openbanking.PSU{IPAddress: customerIP},
		TPPRedirectURI: "https://app.example/payment-done",
	})
	if err != nil {
		return "", "", err // do not repeat it if monobank.MayHaveBeenDone(err)
	}
	started, err := tpp.StartPaymentAuthorisation(ctx, openbanking.CreditTransfers,
		payment.PaymentID, openbanking.AuthorisationOptions{})
	if err != nil {
		return payment.PaymentID, "", err
	}
	if started.Links.SCARedirect != nil {
		link = started.Links.SCARedirect.Href
	}
	return payment.PaymentID, link, nil
}

// isPaid tells whether the money has left the payer's account.
func isPaid(ctx context.Context, tpp *openbanking.Client, paymentID string) (bool, error) {
	status, err := tpp.PaymentStatus(ctx, openbanking.CreditTransfers, paymentID)
	if err != nil {
		return false, err
	}
	return status.TransactionStatus.IsDebited(), nil
}

// endregion

// created answers 201, as the bank does for something new.
func created(body string) monobanktest.Responder {
	return monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, body)
	})
}

func TestOpenBanking(t *testing.T) {
	const iban, other, ip = "UA413220010000026206347644036", "UA173220010000026002700000121", "192.0.2.1"
	if _, err := newTPP([]byte("not a certificate"), nil); err == nil {
		t.Fatal("a client without a certificate")
	}
	s := monobanktest.NewServer(t)
	tpp := openbanking.New(s.Option())
	defer tpp.Close()
	const consents = "/ext/v2/consents/account-access"
	s.Handle("POST", consents, created(`{"consentId":"c-1","consentStatus":"received"}`))
	s.Handle("POST", consents+"/c-1/authorisations", created(
		`{"authorisationId":"a-1","scaStatus":"started","_links":{"scaRedirect":{"href":"https://bank.example/sca"}}}`))
	id, link, err := askConsent(t.Context(), tpp, iban, ip)
	if err != nil || id != "c-1" || link != "https://bank.example/sca" {
		t.Fatal(id, link, err)
	}
	s.Handle("GET", consents+"/c-1/status", monobanktest.Sequence(
		monobanktest.JSON(`{"consentStatus":"valid"}`), monobanktest.JSON(`{"consentStatus":"rejected"}`)))
	if err := waitForConsent(t.Context(), tpp, id); err != nil {
		t.Fatal(err)
	}
	if err := waitForConsent(t.Context(), tpp, id); err == nil {
		t.Fatal("a rejected consent was accepted")
	}
	s.Handle("GET", "/ext/v2/accounts", monobanktest.JSON(`{"accounts":[{"resourceId":"r-1","iban":"`+iban+`","currency":"UAH"}]}`))
	if list, err := accounts(t.Context(), tpp, id); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}

	const payments = "/ext/v2/payments/credit-transfers"
	s.Handle("POST", payments, created(`{"paymentId":"p-1","transactionStatus":"RCVD"}`))
	s.Handle("POST", payments+"/p-1/authorisations", created(`{"authorisationId":"a-2","scaStatus":"started"}`))
	id, link, err = startPayment(t.Context(), tpp, iban, other, ip)
	if err != nil || id != "p-1" || link != "" {
		t.Fatal(id, link, err)
	}
	s.Handle("GET", payments+"/p-1/status", monobanktest.Sequence(
		monobanktest.JSON(`{"transactionStatus":"RCVD"}`), monobanktest.JSON(`{"transactionStatus":"ACSC"}`)))
	for _, want := range []bool{false, true} {
		if paid, err := isPaid(t.Context(), tpp, id); err != nil || paid != want {
			t.Fatal(paid, err)
		}
	}
}
