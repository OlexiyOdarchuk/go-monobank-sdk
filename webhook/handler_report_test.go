package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nopOnEvent(context.Context, *Response) error { return nil }

// Every rejected POST is reported to OnError, with an error that says
// why and does not carry the body.
func TestHandler_reportsRejectedDeliveries(t *testing.T) {
	var log errLog
	h, _ := newTestHandler(t, Options{OnEvent: nopOnEvent, OnError: log.add, MaxBodyBytes: 4096})

	const marker = "Hijacked"
	tampered := strings.Replace(testWebhookBody, "Поповнення", marker, 1)
	unsigned := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(testWebhookBody))

	cases := []struct {
		name string
		req  *http.Request
		code int
		is   func(error) bool
	}{
		{"missing X-Sign", unsigned, http.StatusUnauthorized, func(err error) bool {
			return strings.Contains(err.Error(), "X-Sign")
		}},
		{"signature encoding", signedPOST(tampered, "not base64!", testServerKeyID), http.StatusUnauthorized, func(err error) bool {
			return errors.Is(err, ErrBadSignatureEncoding)
		}},
		{"bad signature", signedPOST(tampered, testWebhookSign, testServerKeyID), http.StatusUnauthorized, func(err error) bool {
			return errors.Is(err, ErrBadSignature)
		}},
		{"too large", signedPOST(strings.Repeat(marker, 1000), testWebhookSign, testServerKeyID),
			http.StatusRequestEntityTooLarge, func(err error) bool {
				var mbe *http.MaxBytesError

				return errors.As(err, &mbe)
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
