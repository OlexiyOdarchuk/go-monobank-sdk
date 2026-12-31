package skill_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// prepare makes a payment once. key and in.ExternalReference were stored with it
// before the first call. After an error call it again with the same two.
func prepare(ctx context.Context, c *business.Client, key string, in *business.PaymentRequest) (id string, err error) {
	made, first := c.PreparePayment(ctx, key, in)
	if first == nil {
		return made.ID, nil
	}
	if !monobank.MayHaveBeenDone(first) {
		return "", first // refused or not sent: this call made no payment
	}
	// Look for the payment first, then decide whether to repeat.
	if found, err := c.PaymentStateByReference(ctx, in.ExternalReference); err == nil {
		return found.ID, nil
	}
	// Not found, or not known. The same key makes no second payment; for a call
	// without a key stop here and look again later.
	if made, err = c.PreparePayment(ctx, key, in); err != nil {
		return "", errors.Join(first, err) // the first call is still open, whatever the second says
	}

	return made.ID, nil
}

func TestUnknownOutcome(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("POST", "/ext/v1/payment/prepare", monobanktest.Error(502, "bad gateway"))
	s.Handle("GET", "/ext/v1/payment/state", monobanktest.JSON(`{"id":"p-1","state":"DRAFT"}`))
	c := business.New("fake", s.Option(), monobank.WithRetry(1, 0, 0))
	defer c.Close()
	const key = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	payment := &business.PaymentRequest{
		SenderIBAN:  "UA293220010000026000000000001",
		Receiver:    business.PaymentReceiver{IBAN: "UA293220010000026002700000001", EDRPOU: "12345678", Name: "ТОВ"},
		Destination: "оплата за послуги", Amount: 100_000, Currency: "980", ExternalReference: "order-42",
	}
	id, err := prepare(t.Context(), c, key, payment)
	if err != nil || id != "p-1" {
		t.Fatal(id, err)
	}

	// Nothing is found, and the repeat is refused: the first call is still open.
	statuses := []int{502, 400}
	s.Handle("POST", "/ext/v1/payment/prepare", monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(statuses[0])
		statuses = statuses[1:]
	}))
	s.Handle("GET", "/ext/v1/payment/state", monobanktest.Error(400, "not found"))
	if _, err = prepare(t.Context(), c, key, payment); !monobank.MayHaveBeenDone(err) || len(statuses) != 0 {
		t.Fatal("expected an unknown outcome after both calls:", err)
	}
}
