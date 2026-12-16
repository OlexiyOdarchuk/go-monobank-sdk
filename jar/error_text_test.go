package jar_test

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

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

func TestAPIErrorTextWithoutBody(t *testing.T) {
	body := []byte(`{"owner":"Олена Коваленко","phone":"+380671234567"}`)
	cases := []struct {
		err  *jar.APIError
		want string
	}{
		{&jar.APIError{StatusCode: 500, Body: body}, "jar: 500"},
		{&jar.APIError{StatusCode: 500, ErrCode: "E1", Body: body}, "jar: 500 E1"},
		{&jar.APIError{StatusCode: 429, ErrCode: "TMR", ErrText: "boom", Body: body}, "jar: 429 TMR: boom"},
		{&jar.APIError{StatusCode: 429, ErrorDescription: "Too many requests", Body: body}, "jar: 429: Too many requests"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, c.err.Error())
	}
}

const longJarID = "5fZbC1qYUsJk2dVr8WqTgN7aX3hMpLe"

func TestTransportErrorOmitsJarID(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close() // connection refused from now on

	c, err := jar.New(jar.WithAPIBaseURL(base))
	require.NoError(t, err)
	_, err = c.ByLongID(context.Background(), longJarID)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), longJarID)
	assert.Contains(t, err.Error(), "/bank/jar/***")

	var ue *url.Error
	require.ErrorAs(t, err, &ue)
	assert.NotContains(t, ue.URL, longJarID)
	var opErr *net.OpError
	assert.ErrorAs(t, err, &opErr, "the cause stays reachable")
}

func TestTransportTimeoutOmitsJarID(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)

	c, err := jar.New(jar.WithAPIBaseURL(srv.URL))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = c.ByLongID(ctx, longJarID)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), longJarID)
	assert.True(t, errors.Is(err, context.DeadlineExceeded), err.Error())
	var ue *url.Error
	require.ErrorAs(t, err, &ue)
	assert.True(t, ue.Timeout())
	assert.False(t, strings.Contains(ue.URL, longJarID))
}
