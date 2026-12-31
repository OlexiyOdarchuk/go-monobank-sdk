package jar_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

func TestWithHTTPClient_isApplied(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"jarId":"x","title":"T","ownerName":"O","amount":1,"goal":2,"currency":980}`))
	}))
	defer srv.Close()

	custom := &http.Client{Timeout: 5 * time.Second}
	c, errNew := jar.New(
		jar.WithHTTPClient(custom),
		jar.WithAPIBaseURL(srv.URL),
	)
	require.NoError(t, errNew)
	info, err := c.ByLongID(context.Background(), "x")
	require.NoError(t, err)
	assert.Equal(t, "x", info.JarID)
}

func TestWithHTTPClient_nilKeepsDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jarId":"x","amount":1,"currency":980,"extJarId":"x"}`))
	}))
	defer srv.Close()

	c, errNew := jar.New(
		jar.WithHTTPClient(nil),
		jar.WithAPIBaseURL(srv.URL),
		jar.WithSendBaseURL(srv.URL),
	)
	require.NoError(t, errNew)
	require.NotPanics(t, func() {
		_, err := c.ByLongID(context.Background(), "x")
		assert.NoError(t, err)
	})
	require.NotPanics(t, func() {
		_, err := c.ByShortID(context.Background(), "x")
		assert.NoError(t, err)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWithHTTPClient_nilKeepsEarlierClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jarId":"x","amount":1,"currency":980}`))
	}))
	defer srv.Close()

	calls := 0
	custom := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return http.DefaultTransport.RoundTrip(r)
	})}
	c, errNew := jar.New(
		jar.WithHTTPClient(custom),
		jar.WithHTTPClient(nil),
		jar.WithAPIBaseURL(srv.URL),
	)
	require.NoError(t, errNew)
	require.NotPanics(t, func() {
		_, err := c.ByLongID(context.Background(), "x")
		assert.NoError(t, err)
	})
	assert.Equal(t, 1, calls)
}
