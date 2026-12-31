package site_test

import (
	"context"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// region: client
// newProvider makes the client of a provider from its private key, a PEM file.
func newProvider(keyPEM []byte) (*corporate.Client, error) {
	key, err := auth.NewCorpAuthMaker(keyPEM)
	if err != nil {
		return nil, err
	}
	return corporate.New(key)
}

// endregion

// region: access
// askAccess asks a customer for their accounts and statements, and waits for
// the answer. show gives them the link or a QR code of it. Store the request
// id with the customer: every later call needs it.
func askAccess(ctx context.Context, provider corporate.API, show func(link string)) (requestID string, err error) {
	request, err := provider.Auth(ctx, "", auth.PermSt, auth.PermPI)
	if err != nil {
		return "", err
	}
	show(request.AcceptURL)
	for {
		err := provider.CheckAuth(ctx, request.RequestID)
		switch {
		case err == nil:
			return request.RequestID, nil
		case corporate.IsAuthPending(err):
			// not answered yet
		case corporate.AuthReasonOf(err) == corporate.AuthReasonRejected:
			return "", errors.New("the customer declined")
		default:
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// endregion

// region: read
// customerStatement reads the last week of one account of the customer.
func customerStatement(ctx context.Context, provider corporate.API, requestID string, account bank.Account) (bank.Transactions, error) {
	rows, err := provider.Transactions(ctx, requestID, account.AccountID, time.Now().AddDate(0, 0, -7), time.Time{})
	rows.SetAccountCurrency(account.Currency)
	return rows, err
}

// endregion

// region: sign
// askSignature asks to sign a document in the monobank app and returns the
// link for the signer. hash is the DSTU 7564 (Kupyna-256) hash of the file, 64
// hex digits. Store the request id: the state is read by it.
func askSignature(ctx context.Context, provider corporate.API, hash, link string) (*corporate.SignatureCreateResponse, error) {
	return provider.SignatureCreate(ctx, &corporate.SignatureCreateRequest{
		Documents: []corporate.Document{{
			Name:     "Agreement 42",
			Type:     corporate.DocTypePDF,
			Link:     link, // the signer reads the document there
			Hash:     hash,
			HashType: corporate.HashDstu256,
		}},
		CallbackURL: "https://app.example/monobank/signature/a-long-random-part",
	})
}

// isSigned reads the state from the bank. The callback is not signed, so take
// it only as a sign that it is time to ask.
func isSigned(ctx context.Context, provider corporate.API, requestID string) (bool, error) {
	status, err := provider.SignatureStatus(ctx, requestID)
	if err != nil {
		return false, err
	}
	return status.IsSigned(), nil
}

// endregion

// providerKey makes a new private key as openssl ecparam -genkey writes it.
func providerKey(t *testing.T) []byte {
	t.Helper()
	key, err := secp256k1.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	der, err := asn1.Marshal(struct {
		Version int
		Key     []byte
		Curve   asn1.ObjectIdentifier `asn1:"explicit,tag:0"`
	}{1, key.Serialize(), asn1.ObjectIdentifier{1, 3, 132, 0, 10}})
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

func TestProvider(t *testing.T) {
	keyPEM := providerKey(t)
	if _, err := newProvider(keyPEM); err != nil {
		t.Fatal(err)
	}
	key, err := auth.NewCorpAuthMaker(keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	s := monobanktest.NewServer(t)
	provider, err := corporate.New(key, s.Option())
	if err != nil {
		t.Fatal(err)
	}
	s.Handle("POST", "/personal/auth/request", monobanktest.JSON(
		`{"tokenRequestId":"req-1","acceptUrl":"https://mbnk.example/auth/req-1"}`))
	s.Handle("GET", "/personal/auth/request", monobanktest.JSON(`{"validUntil":"2027-12-01T00:00:00Z"}`))
	var shown string
	id, err := askAccess(t.Context(), provider, func(link string) { shown = link })
	if err != nil || id != "req-1" || shown != "https://mbnk.example/auth/req-1" {
		t.Fatal(id, shown, err)
	}
	s.Handle("GET", "/personal/auth/request", monobanktest.Error(401, string(corporate.AuthReasonRejected)))
	if _, err := askAccess(t.Context(), provider, func(string) {}); err == nil || err.Error() != "the customer declined" {
		t.Fatal(err)
	}
	s.HandlePrefix("GET", "/personal/statement/acc/", monobanktest.JSON(
		`[{"id":"1","time":`+nowUnix()+`,"amount":-4100,"operationAmount":-100,"currencyCode":840}]`))
	rows, err := customerStatement(t.Context(), provider, "req-1", bank.Account{AccountID: "acc", Currency: currency.UAH})
	if err != nil || len(rows) != 1 || rows[0].Amount.Code != currency.UAH {
		t.Fatal(rows, err)
	}

	s.Handle("POST", "/personal/signature/create", monobanktest.JSON(`{"requestId":"sig-1","deeplink":"https://mbnk.example/sig-1"}`))
	made, err := askSignature(t.Context(), provider, strings.Repeat("ab", 32), "https://app.example/agreement-42.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{false, true} {
		status := map[bool]string{false: "pending", true: "signed"}[want]
		s.Handle("GET", "/personal/signature/status", monobanktest.JSON(`{"requestId":"sig-1","documents":[{"name":"a","status":"`+status+`"}]}`))
		if signed, err := isSigned(t.Context(), provider, made.RequestID); err != nil || signed != want {
			t.Fatal(signed, err)
		}
	}
}
