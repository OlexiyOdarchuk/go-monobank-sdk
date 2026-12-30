package acquiring_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func TestRefundExample(t *testing.T) {
	refund := &acquiring.PartialCancelRequest{InvoiceID: "inv", ExtRef: "ref", Amount: 1500}
	for _, tc := range []struct {
		name  string
		first bool
		body  string
		want  []acquiring.ProcessingStatus
	}{
		{"first attempt", true, `{"status":"processing"}`, []acquiring.ProcessingStatus{acquiring.StatusProcessing}},
		{"missing", false, `{"cancelList":[{"extRef":"other","status":"success"}]}`, nil},
		{"repeated reference", false, `{"cancelList":[{"extRef":"ref","status":"failure"},{"extRef":"other","status":"processing"},{"extRef":"ref","status":"success"}]}`,
			[]acquiring.ProcessingStatus{acquiring.StatusFailure, acquiring.StatusSuccess}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.first {
					assert.Equal(t, "POST", r.Method)
					assert.Equal(t, "/api/merchant/invoice/cancel", r.URL.Path)
					var sent acquiring.PartialCancelRequest
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
					assert.Equal(t, refund, &sent)
				} else {
					assert.Equal(t, "GET", r.Method)
					assert.Equal(t, "/api/merchant/invoice/status?invoiceId=inv", r.RequestURI)
				}
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			cli := acquiring.New("token", monobank.WithBaseURL(srv.URL))
			got, err := sendOrCheckRefund(t.Context(), cli, refund, tc.first)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}
