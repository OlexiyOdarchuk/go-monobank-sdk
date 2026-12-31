package skill_test

import (
	"context"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// prepare makes a payment once. key and in.ExternalReference were stored with it
// before the first call. After an error call it again with the same two.
func prepare(ctx context.Context, c *business.Client, key string, in *business.PaymentRequest) (id string, err error) {
	made, err := c.PreparePayment(ctx, key, in)
	if err == nil {
		return made.ID, nil
	}
	if !monobank.MayHaveBeenDone(err) {
		return "", err // refused or not sent: this call made no payment
	}
	// Look for the payment first, then decide whether to repeat.
	if found, err := c.PaymentStateByReference(ctx, in.ExternalReference); err == nil {
		return found.ID, nil
	}
	// Not found, or not known. The same key makes no second payment; for a call
	// without a key stop here and look again later.
	if made, err = c.PreparePayment(ctx, key, in); err != nil {
		return "", err
	}

	return made.ID, nil
}

func TestUnknownOutcome(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("POST", "/ext/v1/payment/prepare", monobanktest.Error(502, "bad gateway"))
	s.Handle("GET", "/ext/v1/payment/state", monobanktest.JSON(`{"id":"p-1","state":"DRAFT"}`))
	c := business.New("fake", s.Option(), monobank.WithRetry(1, 0, 0))
	defer c.Close()
	id, err := prepare(t.Context(), c, "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d", &business.PaymentRequest{
		SenderIBAN:  "UA293220010000026000000000001",
		Receiver:    business.PaymentReceiver{IBAN: "UA293220010000026002700000001", EDRPOU: "12345678", Name: "ТОВ"},
		Destination: "оплата за послуги", Amount: 100_000, Currency: "980", ExternalReference: "order-42",
	})
	if err != nil || id != "p-1" {
		t.Fatal(id, err)
	}
}
