package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
)

// An X-Key-Id that still differs from the cached key after a refresh
// that could not run for this request, with a signature the cached key
// rejects, is answered 503 so Mono delivers it again; the redelivery
// after the throttle verifies.
func TestHandler_recheckWithKeyFetchedAfterArrival(t *testing.T) {
	stalePub := &otherPrivKey().PublicKey
	prov := &fakeKeyProvider{key: &bank.ServerKey{ID: "stale", PubKey: stalePub}}
	var log errLog
	h, err := NewHandler(context.Background(), Options{Keys: prov, OnEvent: nopOnEvent, OnError: log.add})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	clk := useFakeClock(h)

	// Refetched for this request; the id still differs and the
	// signature is not valid: a definite 401.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, signedPOST(testWebhookBody, testWebhookSign, "random"))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, int32(2), prov.calls.Load())

	prov.key = &bank.ServerKey{ID: testServerKeyID, PubKey: testServerPubKey(t)}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "no key fetched after this request arrived")
	assert.Equal(t, int32(2), prov.calls.Load(), "throttle holds")
	errs := log.all()
	require.NotEmpty(t, errs)
	assert.ErrorIs(t, errs[len(errs)-1], ErrBadSignature)
	assert.ErrorIs(t, errs[len(errs)-1], keycache.ErrThrottled)

	clk.Advance(keycache.RefreshInterval)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int32(3), prov.calls.Load())
}

// When the refresh fails, a mismatched X-Key-Id with a signature the
// cached key rejects is answered 503, not 401.
func TestHandler_failedRecheckAnswers503(t *testing.T) {
	prov := &fakeKeyProvider{key: &bank.ServerKey{ID: "stale", PubKey: &otherPrivKey().PublicKey}}
	h, err := NewHandler(context.Background(), Options{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	useFakeClock(h)
	prov.err = errors.New("upstream down")

	w := httptest.NewRecorder()
	h.ServeHTTP(w, validPOST())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}
