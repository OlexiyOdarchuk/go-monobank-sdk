package acquiring

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// Every rejected POST, and every one MaxAge finds stale or undated, is
// reported to OnError, with an error that says why and does not carry the body.
func TestWebhookHandler_reportsRejectedDeliveries(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	other := monobanktest.NewAcquiringWebhookSigner(t)
	var log errLog
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys: &switchProvider{key: keyOf(signer)}, OnEvent: nopOnEvent, OnError: log.add,
		MaxAge: time.Hour, MaxBodyBytes: 4096,
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	clk := useFakeClock(h)

	const marker = "p2_marker"
	body := func(modified string) []byte {
		return signer.MarshalBody(t, &InvoiceStatusResponse{InvoiceID: marker, Status: InvoiceSuccess, Currency: 980, ModifiedDate: modified})
	}
	fresh := time.Now().UTC().Format(time.RFC3339)
	unsigned := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body(fresh)))
	badEncoding := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body(fresh)))
	badEncoding.Header.Set("X-Sign", "not base64!")

	cases := []struct {
		name string
		req  *http.Request
		code int
		is   func(error) bool
	}{
		{"missing X-Sign", unsigned, http.StatusUnauthorized, func(err error) bool {
			return strings.Contains(err.Error(), "X-Sign")
		}},
		{"signature encoding", badEncoding, http.StatusUnauthorized, func(err error) bool {
			return errors.Is(err, ErrBadSignatureEncoding)
		}},
		{"other key", other.Request(t, http.MethodPost, "/webhook", body(fresh)), http.StatusUnauthorized, func(err error) bool {
			return errors.Is(err, ErrBadSignature)
		}},
		{"stale", signer.Request(t, http.MethodPost, "/webhook", body("2000-01-01T00:00:00Z")), http.StatusOK, func(err error) bool {
			return errors.Is(err, ErrWebhookStale)
		}},
		{"no timestamp", signer.Request(t, http.MethodPost, "/webhook", body("")), http.StatusOK, func(err error) bool {
			return errors.Is(err, ErrWebhookNoTimestamp)
		}},
		{"too large", signer.Request(t, http.MethodPost, "/webhook", bytes.Repeat([]byte("x"), 4097)),
			http.StatusRequestEntityTooLarge, func(err error) bool {
				var mbe *http.MaxBytesError

				return errors.As(err, &mbe)
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Past the refresh window, so "other key" refetches and gets
			// a definite answer.
			clk.Advance(time.Hour)
			before := len(log.all())
			w := httptest.NewRecorder()
			h.ServeHTTP(w, tc.req)
			assert.Equal(t, tc.code, w.Code)
			errs := log.all()[before:]
			require.Len(t, errs, 1)
			assert.True(t, tc.is(errs[0]), "unexpected error: %v", errs[0])
			assert.NotContains(t, errs[0].Error(), marker, "the body stays out of OnError")
		})
	}
}
