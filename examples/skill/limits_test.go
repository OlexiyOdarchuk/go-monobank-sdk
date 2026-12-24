package skill_test

import (
	"errors"
	"net/http"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func TestRateLimit(t *testing.T) {
	s := monobanktest.NewServer(t)
	s.Handle("GET", "/personal/client-info", monobanktest.Error(429, "slow down"))
	// One attempt: a 429 is retried by default.
	c := personal.New("fake", s.Option(), monobank.WithRetry(1, 0, 0))
	defer c.Close()
	_, err := c.ClientInfo(t.Context())
	var apiErr *monobank.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Fatal("expected a rate limit response")
	}
}
