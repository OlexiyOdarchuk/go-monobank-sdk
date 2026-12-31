package personal

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// A statement request the client retried is followed by the full pause
// after its last attempt: counted from the first one, the next window
// would come too early for the bank's limit.
func TestTransactionsRange_pacingCountsFromLastAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var at []time.Time
		c := New("tok", monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			at = append(at, time.Now())
			resp := &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(`[]`)), Request: r,
			}
			if len(at) == 1 {
				resp.StatusCode = http.StatusTooManyRequests
				resp.Header.Set("Retry-After", "20")
			}

			return resp, nil
		})))

		to := time.Now()
		_, err := c.TransactionsRange(t.Context(), "acc", to.Add(-40*24*time.Hour), to)

		require.NoError(t, err)
		require.Len(t, at, 3, "the first window twice, the second once")
		assert.Equal(t, 20*time.Second, at[1].Sub(at[0]))
		assert.Equal(t, monobank.DefaultStatementPacing, at[2].Sub(at[1]))
	})
}

func TestPersonalLimiterKeys(t *testing.T) {
	customer, empty := "customer", ""
	for _, tc := range []struct {
		name  string
		plain bool
		key   *string
		first time.Duration
	}{
		{name: "route default"},
		{name: "explicit key", key: &customer, first: time.Minute},
		{name: "explicit empty key", key: &empty, first: time.Minute},
		{name: "plain limiter", plain: true, first: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.key != nil {
					ctx = monobank.WithLimiterKey(ctx, *tc.key)
				}
				var limiter monobank.RateLimiter = monobank.NewKeyedLimiter(time.Minute, 1, 0)
				if tc.plain {
					limiter = monobank.NewLimiter(time.Minute, 1)
				}
				c := limitedClient(limiter)
				_, err := c.ClientInfo(ctx)
				require.NoError(t, err)
				// The first statement waits only if it shares the bucket
				// of client-info; the next ones, for any account, wait.
				for i, id := range []string{"a", "b", "b"} {
					start := time.Now()
					_, err = c.Transactions(ctx, id, start, time.Time{})
					require.NoError(t, err)
					want := time.Minute
					if i == 0 {
						want = tc.first
					}
					assert.Equal(t, want, time.Since(start))
				}
			})
		})
	}
}

func TestPersonalRouteLimiterKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		c := limitedClient(monobank.NewKeyedLimiter(time.Minute, 1, 0))
		waited := func(call func() error) time.Duration {
			start := time.Now()
			require.NoError(t, call())

			return time.Since(start)
		}
		clientInfo := func() error {
			_, err := c.ClientInfo(ctx)

			return err
		}
		statement := func() error {
			_, err := c.Transactions(ctx, "a", time.Now(), time.Time{})

			return err
		}
		payments := []func() error{
			func() error {
				_, err := c.CreatePayment(ctx, PaymentCreateRequest{
					ExternalID:  "order",
					Receiver:    PaymentReceiver{Type: PaymentReceiverPhone, Phone: "0500000000"},
					Amount:      money.New(15000, currency.UAH),
					Purpose:     "purpose",
					CallbackURL: "https://example.test/callback",
				})

				return err
			},
			func() error {
				_, err := c.PaymentStatus(ctx, "001")

				return err
			},
			func() error {
				_, err := c.CancelPayment(ctx, "001")

				return err
			},
		}

		// Client-info goes first: a payment route without its own key
		// would share its bucket.
		for _, call := range append([]func() error{clientInfo, statement}, payments...) {
			assert.Zero(t, waited(call))
		}
		time.Sleep(time.Minute)
		for _, call := range payments {
			assert.Zero(t, waited(call))
			assert.Equal(t, time.Minute, waited(call))
		}
	})
}

// limitedClient returns a client behind limiter whose requests all succeed
// at once, so that any time a call takes is the limiter's.
func limitedClient(limiter monobank.RateLimiter) *Client {
	return New("test", monobank.WithRateLimiter(limiter), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"clientId":"c1","paymentId":"001","status":"awaiting_confirmation"}`
		switch r.URL.Path {
		case "/personal/payment/create", "/personal/payment/status", "/personal/payment/cancel", "/personal/client-info":
		default:
			body = "[]"
		}

		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})))
}

// Disable range pacing to isolate the limiter on each attempt and page.
func TestStatementPagesAndRetriesUseSameBucket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts []time.Time
		doer := doerFunc(func(r *http.Request) (*http.Response, error) {
			attempts = append(attempts, time.Now())
			status := http.StatusOK
			if len(attempts) == 1 {
				status = http.StatusServiceUnavailable
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("[]")), Request: r}, nil
		})
		c := New("test", monobank.WithStatementPacing(0), monobank.WithRateLimiter(monobank.NewKeyedLimiter(time.Minute, 1, 0)), monobank.WithHTTPDoer(doer))
		end := time.Now()
		_, err := c.TransactionsRange(t.Context(), "account", end.Add(-40*24*time.Hour), end)
		require.NoError(t, err)
		require.Equal(t, []time.Time{end, end.Add(time.Minute), end.Add(2 * time.Minute)}, attempts)
	})
}

// A hook can pass the request context to a different endpoint. Only
// explicit caller keys should follow it to the new request.
func TestNestedLimiterKey(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var client *Client
			hook := func(r *http.Request) {
				if r.URL.Path == "/personal/client-info" {
					return
				}
				_, err := client.ClientInfo(r.Context())
				require.NoError(t, err)
			}
			client = New("token", monobank.WithRateLimiter(monobank.NewKeyedLimiter(time.Minute, 1, 0)), monobank.WithRequestHook(hook), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				body := "[]"
				if r.URL.Path == "/personal/client-info" {
					body = `{"clientId":"c1"}`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})))
			ctx, want := t.Context(), time.Duration(0)
			if explicit {
				ctx = monobank.WithLimiterKey(ctx, "customer")
				want = time.Minute
			}
			start := time.Now()
			_, err := client.Transactions(ctx, "a", start, time.Time{})
			require.NoError(t, err)
			assert.Equal(t, want, time.Since(start))
		})
	}
}
