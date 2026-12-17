package installment_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// Fake credentials and path prefix in a base URL: errors show only the
// scheme and host of a base URL.
const (
	baseUser   = "instuser"
	basePass   = "instpass"
	basePrefix = "tenantprefix"
	baseQuery  = "instquery"
)

func assertBaseURLMasked(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	for _, s := range []string{baseUser, basePass, basePrefix, baseQuery} {
		assert.NotContains(t, err.Error(), s)
		for e := err; e != nil; e = errors.Unwrap(e) {
			assert.NotContains(t, e.Error(), s)
		}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		for _, s := range []string{baseUser, basePass, basePrefix, baseQuery} {
			assert.NotContains(t, ue.URL, s)
		}
	}
}

func TestNewInsecureBaseURLErrorMasksURL(t *testing.T) {
	base := "http://" + baseUser + ":" + basePass + "@inst.example/" + basePrefix + "?q=" + baseQuery
	_, err := installment.New(testStoreID, testSecret, installment.WithBaseURL(base))
	assertBaseURLMasked(t, err)
	assert.ErrorIs(t, err, installment.ErrInsecureBaseURL)
	assert.Contains(t, err.Error(), "http://inst.example/***")
}

// refuseConn fails every request the way dialing a closed port does. It
// opens no socket: the port of a closed httptest.Server can be taken by
// another test's server before the request is sent.
var refuseConn = roundTripFunc(func(*http.Request) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
})

func TestTransportErrorMasksBaseURL(t *testing.T) {
	const host = "inst.example"
	base := "https://" + baseUser + ":" + basePass + "@" + host + "/" + basePrefix

	c, err := installment.New(testStoreID, testSecret,
		installment.WithBaseURL(base),
		installment.WithHTTPClient(&http.Client{Transport: refuseConn}),
	)
	require.NoError(t, err)

	_, err = c.OrderState(context.Background(), "order-1")
	assertBaseURLMasked(t, err)
	assert.Contains(t, err.Error(), "https://"+host+"/***/api/order/state")
	var opErr *net.OpError
	assert.ErrorAs(t, err, &opErr, "the cause stays reachable")

	_, err = c.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "order-1"})
	assertBaseURLMasked(t, err)
	assert.Contains(t, err.Error(), "https://"+host+"/***/api/order/guarantee/letter")
	assert.ErrorAs(t, err, &opErr, "the cause stays reachable")
}

func TestTransportTimeoutMasksBaseURL(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)
	base := strings.Replace(srv.URL, "http://", "http://"+baseUser+":"+basePass+"@", 1) + "/" + basePrefix

	c, err := installment.New(testStoreID, testSecret, installment.WithBaseURL(base))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = c.OrderState(ctx, "order-1")
	assertBaseURLMasked(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	var ue *url.Error
	require.ErrorAs(t, err, &ue)
	assert.True(t, ue.Timeout())
	var ne net.Error
	require.ErrorAs(t, err, &ne)
	assert.True(t, ne.Timeout())
}

func TestUnparsableBaseURLErrorMasksURL(t *testing.T) {
	base := "https://" + baseUser + ":" + basePass + "@inst example.com/" + basePrefix
	c, err := installment.New(testStoreID, testSecret, installment.WithBaseURL(base))
	require.NoError(t, err)

	_, err = c.OrderState(context.Background(), "order-1")
	assertBaseURLMasked(t, err)
	var ue *url.Error
	assert.ErrorAs(t, err, &ue)

	_, err = c.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "order-1"})
	assertBaseURLMasked(t, err)
	assert.ErrorAs(t, err, &ue)
}
