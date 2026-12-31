package installment_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// WithRetry is for the calls that only read: each write reaches the server
// once after a 502.
func TestWritesAreSentOnce(t *testing.T) {
	for name, call := range map[string]func(*installment.Client) error{
		"CreateOrder":  func(c *installment.Client) error { return errOf(c.CreateOrder(t.Context(), minimumsOrder())) },
		"ConfirmOrder": func(c *installment.Client) error { return errOf(c.ConfirmOrder(t.Context(), "o")) },
		"RejectOrder":  func(c *installment.Client) error { return errOf(c.RejectOrder(t.Context(), "o")) },
		"ReturnOrder": func(c *installment.Client) error {
			return errOf(c.ReturnOrder(t.Context(), &installment.ReturnRequest{
				OrderID: "o", StoreReturnID: "RET-1", Sum: installment.NewMoney(1, 0),
			}))
		},
		"CreateQRCartWithResponse": func(c *installment.Client) error {
			return errOf(c.CreateQRCartWithResponse(t.Context(), &installment.CreateQRCartRequest{
				QRID: "q", StoreOrderID: "123e4567-e89b-12d3-a456-426614174000",
				ResultCallback: "https://shop.example/cb", Products: minimumsProducts(),
			}))
		},
		"CancelQRCart": func(c *installment.Client) error { return c.CancelQRCart(t.Context(), "q") },
	} {
		t.Run(name, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n.Add(1)
				w.WriteHeader(http.StatusBadGateway)
			}))
			defer srv.Close()
			c, err := installment.New("store", "secret", installment.WithBaseURL(srv.URL),
				installment.WithRetry(3, time.Millisecond, time.Millisecond))
			require.NoError(t, err)

			var apiErr *installment.APIError
			require.ErrorAs(t, call(c), &apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}
