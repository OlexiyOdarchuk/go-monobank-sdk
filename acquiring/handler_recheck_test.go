package acquiring

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keycache"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// A signature that fails against a key fetched before the request
// arrived, when the throttle allows no fetch now, is answered 503 so
// Mono delivers it again; the redelivery after the throttle verifies.
func TestWebhookHandler_recheckWithKeyFetchedAfterArrival(t *testing.T) {
	old := monobanktest.NewAcquiringWebhookSigner(t)
	rotated := monobanktest.NewAcquiringWebhookSigner(t)
	unknown := monobanktest.NewAcquiringWebhookSigner(t)
	prov := &switchProvider{key: keyOf(old)}
	var log errLog
	var events int
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
		Keys: prov, OnError: log.add,
		OnEvent: func(context.Context, *InvoiceStatusResponse) error {
			events++

			return nil
		},
	})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	clk := useFakeClock(h)

	post := func(s *monobanktest.AcquiringWebhookSigner) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, s.Request(t, http.MethodPost, "/webhook", testBody(t, s)))

		return w.Code
	}

	// Refetched for this request and still not valid: a definite 401.
	assert.Equal(t, http.StatusUnauthorized, post(unknown))
	assert.Equal(t, int32(2), prov.calls.Load())

	prov.set(keyOf(rotated), nil)
	assert.Equal(t, http.StatusServiceUnavailable, post(rotated), "no key fetched after this request arrived")
	assert.Equal(t, int32(2), prov.calls.Load(), "throttle holds")
	errs := log.all()
	assert.ErrorIs(t, errs[len(errs)-1], ErrBadSignature)
	assert.ErrorIs(t, errs[len(errs)-1], keycache.ErrThrottled)
	assert.Zero(t, events)

	clk.Advance(keycache.RefreshInterval)
	assert.Equal(t, http.StatusOK, post(rotated))
	assert.Equal(t, int32(3), prov.calls.Load())
	assert.Equal(t, 1, events)
}

// When the refetch fails, a signature the cached key rejects is
// answered 503, not 401.
func TestWebhookHandler_failedRecheckAnswers503(t *testing.T) {
	old := monobanktest.NewAcquiringWebhookSigner(t)
	rotated := monobanktest.NewAcquiringWebhookSigner(t)
	prov := &switchProvider{key: keyOf(old)}
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	require.NoError(t, h.Warm(context.Background()))
	clk := useFakeClock(h)
	prov.set(nil, errors.New("upstream down"))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, rotated.Request(t, http.MethodPost, "/webhook", testBody(t, rotated)))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)

	clk.Advance(time.Minute)
	prov.set(keyOf(rotated), nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, rotated.Request(t, http.MethodPost, "/webhook", testBody(t, rotated)))
	assert.Equal(t, http.StatusOK, w.Code)
}

// recheck is the longest a delivery signed with a rotated key may have
// to wait for a key fetch.
const recheck = 30 * time.Second

// warmWithClock installs a fake clock at the current time before Warm,
// so the key fetched by Warm opens a real refresh window.
func warmWithClock(t *testing.T, h *WebhookHandler) *fakeClock {
	t.Helper()
	clk := &fakeClock{now: time.Now()}
	h.keys.Now = clk.Now
	require.NoError(t, h.Warm(context.Background()))

	return clk
}

// Right after Warm a bad signature is answered 503, not 401: the key
// was fetched before the request arrived and cannot be refetched yet.
// A delivery signed with a key rotated after Warm is accepted once
// the short recheck interval has passed.
func TestWebhookHandler_afterWarm(t *testing.T) {
	old := monobanktest.NewAcquiringWebhookSigner(t)
	rotated := monobanktest.NewAcquiringWebhookSigner(t)
	prov := &switchProvider{key: keyOf(old)}
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	clk := warmWithClock(t, h)
	prov.set(keyOf(rotated), nil)

	post := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, rotated.Request(t, http.MethodPost, "/webhook", testBody(t, rotated)))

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

// Requests whose signature never verifies cost at most one key fetch
// per refresh interval.
func TestWebhookHandler_atMostOneKeyFetchPerInterval(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	unknown := monobanktest.NewAcquiringWebhookSigner(t)
	prov := &switchProvider{key: keyOf(signer)}
	h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{Keys: prov, OnEvent: nopOnEvent})
	require.NoError(t, err)
	clk := warmWithClock(t, h)
	body := testBody(t, unknown)

	for round := 1; round <= 3; round++ {
		clk.Advance(recheck)
		for range 50 {
			h.ServeHTTP(httptest.NewRecorder(), unknown.Request(t, http.MethodPost, "/webhook", body))
		}
		assert.Equal(t, int32(1+round), prov.calls.Load(), "round %d", round)
	}
}
