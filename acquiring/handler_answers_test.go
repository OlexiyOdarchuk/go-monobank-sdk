package acquiring

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// A signature that no key can verify is refused for what it is: the key is
// not fetched for it, and it is not answered as one to check later. The docs
// name only the DER form.
func TestWebhookHandler_malformedSignatureCostsNoFetch(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	for name, sign := range map[string]string{
		"not base64":      "not base64!",
		"64 bytes":        b64(make([]byte, 64)),
		"one integer":     b64([]byte{0x30, 0x03, 0x02, 0x01, 0x01}),
		"bytes after DER": b64([]byte{0x30, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01, 0x00}),
	} {
		t.Run(name, func(t *testing.T) {
			fetches := 0
			reports := 0
			h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
				Keys: funcPubKeyProvider(func(context.Context) (*ServerKey, error) {
					fetches++

					return keyOf(signer), nil
				}),
				OnEvent: nopOnEvent, OnError: func(error) { reports++ },
			})
			require.NoError(t, err)
			post := func() int {
				r := signer.Request(t, http.MethodPost, "/", []byte(invoiceState("a", "success")))
				r.Header.Set("X-Sign", sign)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)

				return w.Code
			}
			assert.Equal(t, http.StatusUnauthorized, post())
			assert.Zero(t, fetches)
			require.NoError(t, h.Warm(context.Background()))
			assert.Equal(t, http.StatusUnauthorized, post(), "not 503")
			assert.Equal(t, 1, fetches)
			assert.Equal(t, 2, reports)
		})
	}
}

func TestDecodeSignature_acceptsEverySignature(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	pub, err := keyOf(signer).Public()
	require.NoError(t, err)
	for i := range 1000 {
		body := string([]byte{byte(i), byte(i >> 8)})
		sign := signatureOf(t, signer, body)
		_, err := decodeSignature(sign)
		require.NoError(t, err)
		require.NoError(t, VerifyWebhook(pub, []byte(body), sign))
	}
}

// OnError hears of a panic, which then goes on to net/http.
func TestWebhookHandler_panicIsReported(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	var errs []error
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys:    funcPubKeyProvider(func(context.Context) (*ServerKey, error) { return keyOf(signer), nil }),
		OnEvent: func(context.Context, *InvoiceStatusResponse) error { panic("SECRET") },
		OnError: func(err error) { errs = append(errs, err) },
	})
	require.NoError(t, err)
	r := signer.Request(t, http.MethodPost, "/", []byte(invoiceState("a", "success")))
	assert.PanicsWithValue(t, "SECRET", func() { h.ServeHTTP(httptest.NewRecorder(), r) })
	require.Len(t, errs, 1)
	assert.Equal(t, "acquiring: a function of the application panicked", errs[0].Error())
}
