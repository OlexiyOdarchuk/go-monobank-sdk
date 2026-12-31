package site_test

import (
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// region: advice
// advice tells what to do about an error of any client of the SDK.
func advice(err error) string {
	var bankError *monobank.APIError
	switch {
	case err == nil:
		return "done"
	case monobank.MayHaveBeenDone(err):
		return "check whether it was done, do not repeat"
	case monobank.NotSent(err):
		return "nothing was sent, repeat later"
	case errors.Is(err, monobank.ErrTooManyRequests):
		return "wait for the limit"
	case errors.As(err, &bankError) && bankError.IsVPNBlocked():
		return "turn the VPN off"
	case errors.As(err, &bankError) && bankError.IsEdgeBlock():
		return "stop the requests from this address"
	case errors.Is(err, monobank.ErrUnauthorized), errors.Is(err, monobank.ErrForbidden):
		return "check the token"
	case bankError != nil:
		return "the bank refused: " + bankError.ErrorDescription
	default:
		return "no answer, repeat later"
	}
}

// endregion

// region: http
// newService makes a client for a server that answers its own users: short
// timeouts, two attempts, a log without tokens and bodies.
func newService(token string, logger *slog.Logger, opts ...monobank.Option) *personal.Client {
	return personal.New(token, append(opts,
		monobank.WithHTTPClient(&http.Client{Timeout: 10 * time.Second}),
		monobank.WithRetry(2, 200*time.Millisecond, 2*time.Second),
		monobank.WithUserAgentPrefix("my-shop/1.4"),
		monobank.WithLogger(logger),
	)...)
}

// endregion

// region: money
// orderTotal adds a delivery fee to a price typed by a person.
func orderTotal(price string, delivery money.Money) (money.Money, error) {
	parsed, err := money.ParseMajor(price, currency.UAH) // "149.99" is 14999 kopiykas
	if err != nil {
		return money.Money{}, err
	}
	return parsed.Add(delivery) // an error if the currencies differ
}

// endregion

func TestAdvice(t *testing.T) {
	s := monobanktest.NewServer(t)
	client := newService("fake", slog.New(slog.DiscardHandler), s.Option())
	defer client.Close()
	cases := map[string]monobanktest.Responder{
		"check the token":                  monobanktest.Error(403, "Unknown 'X-Token'"),
		"the bank refused: invalid period": monobanktest.Error(400, "invalid period"),
	}
	for want, answer := range cases {
		s.Handle("GET", "/personal/client-info", answer)
		_, err := client.ClientInfo(t.Context())
		if got := advice(err); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	plain := personal.New("fake", s.Option(), monobank.WithRetry(1, 0, 0))
	defer plain.Close()
	s.Handle("GET", "/personal/client-info", monobanktest.Error(429, "Too many requests"))
	if _, err := plain.ClientInfo(t.Context()); advice(err) != "wait for the limit" {
		t.Fatal(err)
	}
	s.Handle("POST", "/personal/webhook", monobanktest.Error(502, "bad gateway"))
	if err := plain.SetWebHook(t.Context(), "https://app.example/hook"); advice(err) != "check whether it was done, do not repeat" {
		t.Fatal(err)
	}
	if advice(nil) != "done" {
		t.Fatal("nil")
	}
}

func TestOrderTotal(t *testing.T) {
	got, err := orderTotal("149.99", money.New(50_01, currency.UAH))
	if err != nil || got != money.New(200_00, currency.UAH) {
		t.Fatal(got, err)
	}
	if _, err := orderTotal("149.99", money.New(1, currency.USD)); err == nil {
		t.Fatal("added hryvnias and dollars")
	}
	if _, err := orderTotal("149.999", got); err == nil {
		t.Fatal("rounded the price")
	}
}
