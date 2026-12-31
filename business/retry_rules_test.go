package business

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// answer502Once starts a server that answers 502 to the first request and
// 200 with body to the rest, and returns the Idempotency-Key of each.
func answer502Once(t *testing.T, body string, opts ...monobank.Option) (*Client, func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		keys []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		first := len(keys) == 1
		mu.Unlock()
		if first {
			w.WriteHeader(http.StatusBadGateway)

			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New("tok", append([]monobank.Option{monobank.WithBaseURL(srv.URL),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond)}, opts...)...)

	return c, func() []string {
		mu.Lock()
		defer mu.Unlock()

		return append([]string(nil), keys...)
	}
}

// The three calls with a documented Idempotency-Key are retried by default,
// each attempt with the same key, so the bank can tell a repeat.
func TestIdempotencyKeyCallsAreRetried(t *testing.T) {
	ctx := context.Background()
	recipients := SalaryRecipients{{FullName: "Петренко П.", IBAN: "UA213223130000026007233566001", INN: "2962300713", Amount: 50000}}
	for name, call := range map[string]func(*Client) error{
		"PreparePayment": func(c *Client) error {
			_, err := c.PreparePayment(ctx, testSalaryKey, &PaymentRequest{
				SenderIBAN: "UA293220010000026000000000001", Receiver: PaymentReceiver{IBAN: "UA213223130000026007233566001", EDRPOU: "123", Name: "X"},
				Destination: "test payment", Amount: 100, Currency: "980",
			})

			return err
		},
		"CreateSalaryRegistry": func(c *Client) error {
			_, err := c.CreateSalaryRegistry(ctx, testSalaryKey, &CreateSalaryRegistryRequest{
				RegistryName: "August 2026", SenderIBAN: "UA293220010000026000000000001", SalaryRegistryType: "SALARY",
				From: "2026-08-01", To: "2026-08-31", Recipients: recipients,
			})

			return err
		},
		"SubmitSalaryRegistryBatch": func(c *Client) error {
			_, err := c.SubmitSalaryRegistryBatch(ctx, testSalaryKey, &SubmitSalaryRegistryBatchRequest{
				RegistryReference: "salary-2026-09", SenderIBAN: "UA293220010000026000000000001", SalaryRegistryType: "salary",
				From: "2026-09-01", To: "2026-09-30", Recipients: recipients,
			})

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, keys := answer502Once(t, `{"id":"`+testRegistryID+`","registryReference":"salary-2026-09","state":"SAVED"}`)
			require.NoError(t, call(c))
			assert.Equal(t, []string{testSalaryKey, testSalaryKey}, keys())
		})
	}
}

// FinalizeSalaryRegistry has no key and moves no money: it is sent once
// by default and retried with WithUnsafeRetries.
func TestFinalizeSalaryRegistry_retriedOnlyWithUnsafeRetries(t *testing.T) {
	c, keys := answer502Once(t, `{}`, monobank.WithUnsafeRetries(true))
	require.NoError(t, c.FinalizeSalaryRegistry(context.Background(), "salary-2026-09"))
	assert.Len(t, keys(), 2)

	c, keys = answer502Once(t, `{}`)
	require.Error(t, c.FinalizeSalaryRegistry(context.Background(), "salary-2026-09"))
	assert.Len(t, keys(), 1)
}
