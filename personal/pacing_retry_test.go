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
	for _, tc := range []struct {
		name                        string
		plain, perAccount, explicit bool
		first, second               time.Duration
	}{
		{"per token", false, false, false, 0, time.Minute},
		{"per account", false, true, false, 0, 0},
		{"explicit key", false, true, true, time.Minute, time.Minute},
		{"plain limiter", true, false, false, time.Minute, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.perAccount {
					ctx = WithStatementLimitPerAccount(ctx)
				}
				if tc.explicit {
					ctx = monobank.WithLimiterKey(ctx, "customer")
				}
				var limiter monobank.RateLimiter = monobank.NewKeyedLimiter(time.Minute, 1, 0)
				if tc.plain {
					limiter = monobank.NewLimiter(time.Minute, 1)
				}
				c := New("test", monobank.WithRateLimiter(limiter), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
					body := "[]"
					if r.URL.Path == "/personal/client-info" {
						body = "{}"
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})))
				_, err := c.ClientInfo(ctx)
				require.NoError(t, err)
				for i, id := range []string{"a", "b", "b"} {
					start := time.Now()
					_, err = c.Transactions(ctx, id, start, time.Time{})
					require.NoError(t, err)
					assert.Equal(t, []time.Duration{tc.first, tc.second, time.Minute}[i], time.Since(start))
				}
			})
		})
	}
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
					body = "{}"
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
