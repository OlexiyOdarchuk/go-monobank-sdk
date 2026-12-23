package installment_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

func TestClient_doesNotFollowRedirects(t *testing.T) {
	calls := map[string]func(c *installment.Client) error{
		"JSON": func(c *installment.Client) error {
			return errOf(c.CreateOrder(context.Background(), &installment.CreateOrderRequest{
				ClientPhone: "+380000000000", TotalSum: installment.NewMoney(2, 0),
			}))
		},
		"PDF": func(c *installment.Client) error {
			return errOf(c.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{}))
		},
	}
	for cname, withClient := range map[string]bool{"default client": false, "WithHTTPClient": true} {
		for name, call := range calls {
			t.Run(cname+"/"+name, func(t *testing.T) {
				srv, reached := redirectingServer(t)
				opts := []installment.Option{installment.WithBaseURL(srv.URL)}
				custom := &http.Client{}
				if withClient {
					opts = append(opts, installment.WithHTTPClient(custom))
				}
				c, err := installment.New("store", "secret", opts...)
				require.NoError(t, err)

				var apiErr *installment.APIError
				require.ErrorAs(t, call(c), &apiErr)
				assert.Equal(t, http.StatusTemporaryRedirect, apiErr.StatusCode)
				assert.False(t, reached.Load(), "the redirect target must not be contacted")
				assert.Nil(t, custom.CheckRedirect, "the caller's client is not modified")
			})
		}
	}
}

// redirectingServer answers every request with a 307 to another host
// (localhost instead of 127.0.0.1). The flag reports whether that host
// received a request.
func redirectingServer(t *testing.T) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(other.Close)
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) + "/next"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)

	return srv, &reached
}

// errOf drops a call's result, for tests that only need the error.
func errOf[T any](_ T, err error) error { return err }
