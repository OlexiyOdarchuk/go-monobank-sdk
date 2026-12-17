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

// refuseConn fails every request the way dialing a closed port does. It
// opens no socket: the port of a closed httptest.Server can be taken by
// another test's server before the request is sent.
var refuseConn = roundTripFunc(func(*http.Request) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
})

func TestTransportErrorOmitsJarID(t *testing.T) {
	c, err := jar.New(
		jar.WithAPIBaseURL("https://jar.example"),
		jar.WithHTTPClient(&http.Client{Transport: refuseConn}),
	)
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

// Fake credentials in a base URL: errors show the scheme and host of a
// base URL, as the other clients of the SDK do, never its userinfo.
const (
	baseUser = "jaruser"
	basePass = "jarpass"
)

func assertNoUserinfo(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.NotContains(t, err.Error(), baseUser)
	assert.NotContains(t, err.Error(), basePass)
}

func TestNewInsecureBaseURLErrorMasksURL(t *testing.T) {
	base := "http://" + baseUser + ":" + basePass + "@jar.example/prefix"
	for name, opt := range map[string]jar.Option{
		"api":  jar.WithAPIBaseURL(base),
		"send": jar.WithSendBaseURL(base),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := jar.New(opt)
			assertNoUserinfo(t, err)
			assert.ErrorIs(t, err, jar.ErrInsecureBaseURL)
			assert.Contains(t, err.Error(), "http://jar.example")
		})
	}
}

func TestUnparsableBaseURLErrorMasksURL(t *testing.T) {
	base := "https://" + baseUser + ":" + basePass + "@jar example.com"
	c, err := jar.New(jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base))
	require.NoError(t, err)

	_, err = c.ByLongID(context.Background(), longJarID)
	assertNoUserinfo(t, err)
	assert.NotContains(t, err.Error(), longJarID)
	var ue *url.Error
	assert.ErrorAs(t, err, &ue)

	_, err = c.ByShortID(context.Background(), "client-id")
	assertNoUserinfo(t, err)
	assert.ErrorAs(t, err, &ue)
}

func TestTransportErrorMasksBaseURL(t *testing.T) {
	const host = "jar.example"
	base := "https://" + baseUser + ":" + basePass + "@" + host

	c, err := jar.New(
		jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base),
		jar.WithHTTPClient(&http.Client{Transport: refuseConn}),
	)
	require.NoError(t, err)

	_, err = c.ByLongID(context.Background(), longJarID)
	assertNoUserinfo(t, err)
	assert.Contains(t, err.Error(), "https://"+host+"/bank/jar/***")
	var opErr *net.OpError
	assert.ErrorAs(t, err, &opErr, "the cause stays reachable")

	_, err = c.ByShortID(context.Background(), "client-id")
	assertNoUserinfo(t, err)
	assert.Contains(t, err.Error(), "https://"+host+"/api/handler")
	var ue *url.Error
	require.ErrorAs(t, err, &ue)
	assert.ErrorAs(t, err, &opErr, "the cause stays reachable")
}

// urlTimeoutError is a transport error that names the request URL in its
// text, reports a timeout and wraps context.DeadlineExceeded.
type urlTimeoutError struct{ url string }

func (e *urlTimeoutError) Error() string { return "upstream timeout for " + e.url }
func (e *urlTimeoutError) Timeout() bool { return true }
func (e *urlTimeoutError) Unwrap() error { return context.DeadlineExceeded }

// jarCalls runs each lookup and returns its error.
var jarCalls = map[string]func(c *jar.Client) error{
	"ByLongID": func(c *jar.Client) error {
		_, err := c.ByLongID(context.Background(), longJarID)
		return err
	},
	"ByShortID": func(c *jar.Client) error {
		_, err := c.ByShortID(context.Background(), "client-id")
		return err
	},
}

func TestTransportErrorTextMasksURL(t *testing.T) {
	base := "https://" + baseUser + ":" + basePass + "@jar.example"
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, &urlTimeoutError{url: r.URL.String()}
	})
	c, err := jar.New(
		jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base),
		jar.WithHTTPClient(&http.Client{Transport: rt}),
	)
	require.NoError(t, err)

	for name, call := range jarCalls {
		t.Run(name, func(t *testing.T) {
			err := call(c)
			assertNoUserinfo(t, err)
			assert.NotContains(t, err.Error(), longJarID)
			assert.Contains(t, err.Error(), "https://jar.example/")
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			var ue *url.Error
			require.ErrorAs(t, err, &ue)
			assert.True(t, ue.Timeout())
			for e := error(ue); e != nil; e = errors.Unwrap(e) {
				assert.NotContains(t, e.Error(), basePass, "every level of the chain")
				assert.NotContains(t, e.Error(), longJarID, "every level of the chain")
			}
		})
	}
}

func TestNestedURLErrorMasksURL(t *testing.T) {
	// The transport forwards the request to another host with another
	// http.Client, so the chain holds two *url.Error.
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		fwd := r.Clone(r.Context())
		fwd.URL.Host = "upstream.example"
		fwd.Host = ""
		fwd.RequestURI = ""
		return (&http.Client{Transport: refuseConn}).Do(fwd)
	})
	base := "http://" + baseUser + ":" + basePass + "@127.0.0.1:1"
	c, err := jar.New(
		jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base),
		jar.WithHTTPClient(&http.Client{Transport: rt}),
	)
	require.NoError(t, err)

	for name, call := range jarCalls {
		t.Run(name, func(t *testing.T) {
			err := call(c)
			assertNoUserinfo(t, err)
			assert.NotContains(t, err.Error(), longJarID)
			var opErr *net.OpError
			assert.ErrorAs(t, err, &opErr, "the cause stays reachable")
			var outer *url.Error
			require.ErrorAs(t, err, &outer)
			var inner *url.Error
			require.ErrorAs(t, outer.Err, &inner)
			assert.NotContains(t, inner.URL, baseUser)
			assert.NotContains(t, inner.URL, longJarID)
		})
	}
}
