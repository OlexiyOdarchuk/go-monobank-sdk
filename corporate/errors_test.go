package corporate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestClientInfo_apiError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errorDescription":"client did not approve access"}`))
	})

	_, err := c.ClientInfo(context.Background(), "rq-1")
	require.Error(t, err)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
}

// C2: CheckAuth returns nil only on 200. IsAuthPending is true only for
// the 401 that means "not approved yet"; a client who declined, an
// expired request and a description the spec does not list stop the
// polling loop. AuthReasonOf reports which 401 it was.
func TestCheckAuth_pendingOnlyForUnauthorized(t *testing.T) {
	for _, tc := range []struct {
		status  int
		desc    string
		pending bool
		reason  AuthReason
	}{
		{http.StatusUnauthorized, "X-Request-Id unauthorized", true, AuthReasonPending},
		{http.StatusUnauthorized, "Request is unauthorized yet", true, "Request is unauthorized yet"},
		{http.StatusUnauthorized, "X-Request-Id rejected", false, AuthReasonRejected},
		{http.StatusUnauthorized, "X-Request-Id expired", false, AuthReasonExpired},
		{http.StatusUnauthorized, "X-Request-Id access period expired", false, AuthReasonAccessPeriodExpired},
		{http.StatusUnauthorized, "Permission denied", false, AuthReasonPermissionDenied},
		{http.StatusUnauthorized, "x", false, "x"},
		{http.StatusForbidden, "X-Request-Id unauthorized", false, ""},
		{http.StatusNotFound, "Request not found", false, ""},
	} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"errorDescription":"` + tc.desc + `"}`))
		})

		err := c.CheckAuth(context.Background(), "rq-1")
		require.Error(t, err)
		var apiErr *monobank.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, tc.status, apiErr.StatusCode)
		assert.Equal(t, tc.pending, IsAuthPending(err), "%d %s", tc.status, tc.desc)
		assert.Equal(t, tc.reason, AuthReasonOf(err), "%d %s", tc.status, tc.desc)
	}
	assert.False(t, IsAuthPending(nil))
	assert.Empty(t, AuthReasonOf(nil))

	// An errCode beside the description changes nothing.
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errCode":"UNAUTHORIZED","errorDescription":"X-Request-Id unauthorized"}`))
	})
	assert.True(t, IsAuthPending(c.CheckAuth(t.Context(), "rq-1")))
	_, err := c.CheckAuthStatus(t.Context(), "rq-1")
	assert.True(t, IsAuthPending(err))
}

func TestTransactions_retriesOn5xx(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c, err := New(stubMaker{},
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(3, time.Millisecond, 10*time.Millisecond),
	)
	require.NoError(t, err)

	from := time.Unix(1_700_000_000, 0)
	to := from.Add(time.Hour)
	_, err = c.Transactions(context.Background(), "rq-1", "acc", from, to)
	require.NoError(t, err)
	assert.Equal(t, int32(2), hits.Load(), "expected one retry after 502")
}
