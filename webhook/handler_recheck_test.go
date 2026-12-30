package webhook

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

// recheck is the longest a delivery signed with a rotated key may have
// to wait for a key fetch.
const recheck = 30 * time.Second

// warmWithClock installs a fake clock at the current time before Warm,
// so the key fetched by Warm opens a real refresh window.
func warmWithClock(t *testing.T, h *Handler) *fakeClock {
	t.Helper()
	clk := &fakeClock{now: time.Now()}
	h.keys.Now = clk.Now
	require.NoError(t, h.Warm(context.Background()))

	return clk
}

// Right after Warm, a delivery under a new X-Key-Id whose signature
// the cached key rejects is answered 503, not 401; once the short
// recheck interval has passed it is accepted.
func TestHandler_afterWarm(t *testing.T) {
	prov := &fakeKeyProvider{key: &bank.ServerKey{ID: "stale", PubKey: &otherPrivKey().PublicKey}}
	h, err := NewHandler(context.Background(), Options{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	clk := warmWithClock(t, h)
	prov.key = &bank.ServerKey{ID: testServerKeyID, PubKey: testServerPubKey(t)}

	post := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, validPOST())

		return w.Code
	}
	assert.Equal(t, http.StatusServiceUnavailable, post())
	clk.Advance(recheck - time.Millisecond)
	assert.Equal(t, http.StatusServiceUnavailable, post())
	assert.Equal(t, int32(1), prov.calls.Load())

	clk.Advance(time.Millisecond)
	assert.Equal(t, http.StatusOK, post())
	assert.Equal(t, int32(2), prov.calls.Load())
}

// Requests with an unknown X-Key-Id cost at most one key fetch per
// refresh interval.
func TestHandler_atMostOneKeyFetchPerInterval(t *testing.T) {
	prov := &fakeKeyProvider{key: &bank.ServerKey{ID: testServerKeyID, PubKey: testServerPubKey(t)}}
	h, err := NewHandler(context.Background(), Options{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	clk := warmWithClock(t, h)
	forged := base64.StdEncoding.EncodeToString(make([]byte, 64))

	for round := 1; round <= 3; round++ {
		clk.Advance(recheck)
		for i := range 50 {
			h.ServeHTTP(httptest.NewRecorder(), signedPOST(testWebhookBody, forged, fmt.Sprintf("random-%d", i)))
		}
		assert.Equal(t, int32(1+round), prov.calls.Load(), "round %d", round)
	}
}
