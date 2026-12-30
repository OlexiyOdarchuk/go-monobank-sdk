package jar_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// What the bank sent is escaped in the text and kept as it is in the
// fields.
func TestAPIErrorTextEscapes(t *testing.T) {
	for _, tc := range []struct{ name, sent, want string }{
		{"Ukrainian", "Банку не знайдено — п’ять", "Банку не знайдено — п’ять"},
		{"line break", "a\nb", `a\nb`},
		{"carriage return", "a\rb", `a\rb`},
		{"tab", "a\tb", `a\tb`},
		{"NUL", "a\x00b", `a\u{0}b`},
		{"DEL", "a\x7fb", `a\u{7f}b`},
		{"line separator", "a\u2028b", `a\u{2028}b`},
		{"paragraph separator", "a\u2029b", `a\u{2029}b`},
		{"zero-width space", "a\u200bb", `a\u{200b}b`},
		{"bidirectional override", "a\u202eb", `a\u{202e}b`},
		{"backslash", `a\nb`, `a\\nb`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, field := range []string{"errText", "errorDescription"} {
				body, err := json.Marshal(map[string]string{"errCode": tc.sent, field: tc.sent})
				require.NoError(t, err)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write(body)
				}))
				c, err := jar.New(jar.WithAPIBaseURL(srv.URL))
				require.NoError(t, err)
				_, err = c.ByLongID(t.Context(), longJarID)
				srv.Close()

				assert.EqualError(t, err, "jar: 400 "+tc.want+": "+tc.want, field)
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, tc.sent, apiErr.ErrCode)
				assert.Equal(t, tc.sent, apiErr.ErrText+apiErr.ErrorDescription)
				assert.Equal(t, body, apiErr.Body)
			}
		})
	}
}

func TestAPIErrorTextCut(t *testing.T) {
	whole, long := strings.Repeat("ї", 512), strings.Repeat("ї", 511)+"\n!"
	cut := strings.Repeat("ї", 511) + `\n…`
	assert.Equal(t, "jar: 400: "+whole, (&jar.APIError{StatusCode: 400, ErrText: whole}).Error())
	assert.Equal(t, "jar: 400: "+cut, (&jar.APIError{StatusCode: 400, ErrText: long}).Error())
	assert.Equal(t, "jar: 400: "+cut, (&jar.APIError{StatusCode: 400, ErrorDescription: long}).Error())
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
		jar.WithHTTPClient(&http.Client{Transport: refuseConn}), jar.WithRetry(3, time.Millisecond, time.Millisecond),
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
	for name, opt := range map[string]jar.Option{"api": jar.WithAPIBaseURL(base), "send": jar.WithSendBaseURL(base)} {
		_, err := jar.New(opt)
		assertNoUserinfo(t, err)
		assert.ErrorIs(t, err, jar.ErrInvalidBaseURL, name)
	}
}

// The rules are those of the other clients: see TestWithBaseURL_checked.
func TestNewRefusesABaseURL(t *testing.T) {
	for _, base := range []string{
		"", "jar.example", "//jar.example", "https://", "https:/jar.example", "https://jar.example:99999",
		"https://" + baseUser + ":" + basePass + "@jar.example", "https://jar.example?" + basePass, "https://jar.example#" + basePass,
	} {
		for name, opt := range map[string]jar.Option{"api": jar.WithAPIBaseURL(base), "send": jar.WithSendBaseURL(base)} {
			_, err := jar.New(opt)
			assertNoUserinfo(t, err)
			assert.ErrorIs(t, err, jar.ErrInvalidBaseURL, name+" "+base)
		}
	}
}

func TestTransportErrorMasksBaseURL(t *testing.T) {
	const host = "jar.example"
	base := "https://" + host

	c, err := jar.New(
		jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base),
		jar.WithHTTPClient(&http.Client{Transport: refuseConn}), jar.WithRetry(3, time.Millisecond, time.Millisecond),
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
	base := "https://jar.example"
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, &urlTimeoutError{url: r.URL.String()}
	})
	c, err := jar.New(
		jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base),
		jar.WithHTTPClient(&http.Client{Transport: rt}), jar.WithRetry(3, time.Millisecond, time.Millisecond),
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
	base := "http://127.0.0.1:1"
	c, err := jar.New(
		jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base),
		jar.WithHTTPClient(&http.Client{Transport: rt}), jar.WithRetry(3, time.Millisecond, time.Millisecond),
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

// markedPanicError is an error whose Error panics with a marked value.
type markedPanicError struct{}

func (markedPanicError) Error() string { panic("MARK-1") }

// A custom transport may return an error whose Error panics, or a typed
// nil *url.Error. Every level of the returned error prints without the
// jar id and without the panic value.
func TestTransportErrorThatPanicsPrintsEveryLevel(t *testing.T) {
	for name, transportErr := range map[string]error{
		"Error panics":        markedPanicError{},
		"wrapped Error panic": fmt.Errorf("proxy %s: %w", longJarID, markedPanicError{}),
		"typed nil":           (*url.Error)(nil),
	} {
		t.Run(name, func(t *testing.T) {
			rt := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, transportErr })
			c, err := jar.New(jar.WithAPIBaseURL("https://jar.example"), jar.WithHTTPClient(&http.Client{Transport: rt}), jar.WithRetry(3, time.Millisecond, time.Millisecond))
			require.NoError(t, err)
			require.NotPanics(t, func() { _, err = c.ByLongID(context.Background(), longJarID) })
			require.Error(t, err)
			assertEveryLevelPrints(t, err, "MARK", "PANIC", longJarID)
		})
	}
}

// assertEveryLevelPrints checks each fmt form of every level of err.
func assertEveryLevelPrints(t *testing.T, err error, absent ...string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, verb := range []string{"%v", "%+v", "%s", "%q", "%#v"} {
		var s string
		require.NotPanics(t, func() { s = fmt.Sprintf(verb, err) })
		for _, a := range absent {
			assert.NotContains(t, s, a, verb)
		}
	}
	switch x := err.(type) { //nolint:errorlint // every level is checked
	case interface{ Unwrap() []error }:
		for _, e := range x.Unwrap() {
			assertEveryLevelPrints(t, e, absent...)
		}
	case interface{ Unwrap() error }:
		assertEveryLevelPrints(t, x.Unwrap(), absent...)
	}
}
