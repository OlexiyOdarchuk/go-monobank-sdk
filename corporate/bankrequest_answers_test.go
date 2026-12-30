package corporate

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// The spec describes 64 bytes in base64. Anything else is refused for what
// it is: the key is not fetched for it, and the answer is not 503.
func TestBankRequestHandler_malformedSignatureCostsNoFetch(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	for name, sign := range map[string]string{
		"not base64": "not base64!",
		"63 bytes":   base64.StdEncoding.EncodeToString(make([]byte, 63)),
		"DER":        base64.StdEncoding.EncodeToString([]byte{0x30, 0x06, 0x02, 0x01, 0x01, 0x02, 0x01, 0x01}),
	} {
		t.Run(name, func(t *testing.T) {
			fetches := 0
			var errs []error
			h, err := NewBankRequestHandler(BankRequestOptions{
				Keys: keyFunc(func(context.Context) (*bank.ServerKey, error) {
					fetches++

					return b.key, nil
				}),
				OnRequest: func(context.Context, []byte) error { t.Error("OnRequest called"); return nil },
				OnError:   func(err error) { errs = append(errs, err) },
			})
			require.NoError(t, err)
			post := func() int {
				r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(eventOp1))
				r.Header.Set("X-Key-Id", "another key")
				r.Header.Set("X-Sign", sign)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)

				return w.Code
			}
			assert.Equal(t, http.StatusUnauthorized, post())
			assert.Zero(t, fetches)
			require.NoError(t, h.Warm(context.Background()))
			assert.Equal(t, http.StatusUnauthorized, post())
			assert.Equal(t, 1, fetches)
			require.Len(t, errs, 2)
			require.ErrorIs(t, errs[0], ErrBankSignatureEncoding)
		})
	}
}

type keyFunc func(context.Context) (*bank.ServerKey, error)

func (f keyFunc) ServerKey(ctx context.Context) (*bank.ServerKey, error) { return f(ctx) }

// OnError hears of a panic, which then goes on to net/http; a panic of
// OnError itself does not change the answer.
func TestReceivers_panics(t *testing.T) {
	b := newBankSigner(t, testBankKeyID)
	var errs []error
	report := func(err error) { errs = append(errs, err); panic("in OnError") }
	events, err := NewBankRequestHandler(BankRequestOptions{
		Keys: &fakeKeys{keys: []*bank.ServerKey{b.key}}, OnError: report,
		OnRequest: func(context.Context, []byte) error { panic("SECRET") },
	})
	require.NoError(t, err)
	callbacks, err := NewSignatureCallbackHandler(SignatureCallbackOptions{
		OnError: report, OnRequestID: func(context.Context, string) error { panic("SECRET") },
	})
	require.NoError(t, err)
	for h, body := range map[http.Handler]string{events: eventOp1, callbacks: `{"requestId":"x"}`} {
		errs = nil
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("X-Key-Id", testBankKeyID)
		r.Header.Set("X-Sign", b.sign([]byte(body)))
		assert.PanicsWithValue(t, "SECRET", func() { h.ServeHTTP(httptest.NewRecorder(), r) })
		require.Len(t, errs, 1)
		assert.Equal(t, "corporate: a function of the application panicked", errs[0].Error())

		r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(""))
		r.Header.Set("X-Sign", "x")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Contains(t, []int{http.StatusOK, http.StatusBadRequest}, w.Code)
	}
}
