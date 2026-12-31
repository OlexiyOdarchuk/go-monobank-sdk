package openbanking

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// A retried call reaches the bank under the X-Request-ID it was first
// sent with: SetAuth runs on every attempt, but keeps the id already on
// the request, so the generator runs once per call.
func TestRequestIDAuth_stableAcrossRetries(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		call   func(context.Context, *Client) error
	}{
		"DELETE 204": {
			status: http.StatusNoContent,
			call: func(ctx context.Context, c *Client) error {
				return c.RevokeConsent(ctx, "c1")
			},
		},
		"POST 201": {
			status: http.StatusCreated,
			body:   `{"status":"pending"}`,
			call: func(ctx context.Context, c *Client) error {
				_, err := c.RequestTestCertificate(ctx, validCertificateRequest())

				return err
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var (
				mu  sync.Mutex
				ids []string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				ids = append(ids, r.Header.Get(HeaderRequestID))
				first := len(ids) == 1
				mu.Unlock()
				if first {
					w.WriteHeader(http.StatusBadGateway)

					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			var generated int
			gen := func() string {
				generated++

				return "99391c7e-ad88-49ec-a2ad-99ddcb1f772" + strconv.Itoa(generated)
			}
			cli := New(
				monobank.WithBaseURL(srv.URL),
				monobank.WithHTTPClient(srv.Client()),
				monobank.WithAuth(RequestIDAuth{NewRequestID: gen}),
				monobank.WithRetry(2, time.Millisecond, time.Millisecond),
				// RequestTestCertificate is a POST; without this it is not retried.
				monobank.WithUnsafeRetries(true),
			)
			defer func() { _ = cli.Close() }()

			require.NoError(t, tc.call(context.Background(), cli))
			assert.Equal(t, []string{"99391c7e-ad88-49ec-a2ad-99ddcb1f7721", "99391c7e-ad88-49ec-a2ad-99ddcb1f7721"}, ids)
			assert.Equal(t, 1, generated)
		})
	}
}
