package monobank

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// closed is an address on which nothing listens: a port that a test closed
// could be taken by another one.
const closed = "http://127.0.0.1:1"

// noHost is a transport whose lookup of the host fails.
func noHost() *http.Transport {
	return &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}
	}}
}

// The cases are those that the issue names, then the ones around them.
func TestNotSent(t *testing.T) {
	boom := errors.New("boom")
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	soon, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	spent := NewLimiter(time.Hour, 1)
	require.NoError(t, spent.Wait(context.Background()))

	bank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/lost":
			panic(http.ErrAbortHandler)
		case "/slow":
			<-r.Context().Done()
		case "/400":
			w.WriteHeader(http.StatusBadRequest)
		case "/503":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = io.WriteString(w, "{")
		}
	}))
	defer bank.Close()
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.StartTLS()
	defer secure.Close()

	std := func(tr *http.Transport) Option { return WithHTTPClient(&http.Client{Transport: tr}) }
	base := WithBaseURL(bank.URL)
	for name, tc := range map[string]struct {
		opts []Option
		ctx  context.Context
		path string
		want bool
		open bool // MayHaveBeenDone
		is   error
	}{
		"refused connection":                  {opts: []Option{WithBaseURL(closed)}, want: true},
		"refused connection, own client":      {opts: []Option{WithBaseURL(closed), std(&http.Transport{})}, want: true},
		"failed lookup":                       {opts: []Option{base, std(noHost())}, want: true},
		"unknown certificate":                 {opts: []Option{WithBaseURL(secure.URL)}, want: true},
		"limiter, context ended":              {opts: []Option{base, WithRateLimiter(NewLimiter(time.Hour, 1))}, ctx: ended, want: true, is: context.Canceled},
		"limiter, past the deadline":          {opts: []Option{base, WithRateLimiter(spent)}, ctx: soon, want: true, is: context.DeadlineExceeded},
		"limiter of the caller":               {opts: []Option{base, WithRateLimiter(&failFrom{n: 1, err: boom})}, want: true, is: boom},
		"authorizer":                          {opts: []Option{base, WithAuth(&failFrom{n: 1, err: boom})}, want: true, is: boom},
		"settings":                            {opts: []Option{WithBaseURL("http://bank.example")}, want: true, is: ErrInsecureBaseURL},
		"lost answer":                         {opts: []Option{base}, path: "/lost", open: true},
		"timeout after sending":               {opts: []Option{base, WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond})}, path: "/slow", open: true},
		"refusal of the bank":                 {opts: []Option{base}, path: "/400"},
		"answer that cannot be read":          {opts: []Option{base}, open: true},
		"transport that may not report":       {opts: []Option{base, WithHTTPClient(&http.Client{Transport: roundTripFunc(noHost().RoundTrip)})}, open: true},
		"doer that may not report":            {opts: []Option{base, WithHTTPDoer(doerFunc((&http.Client{Transport: noHost()}).Do))}, open: true},
		"limiter after an attempt":            {opts: []Option{base, WithUnsafeRetries(true), WithRateLimiter(&failFrom{n: 2, err: boom})}, path: "/503", is: boom, open: true},
		"authorizer after an attempt":         {opts: []Option{base, WithUnsafeRetries(true), WithAuth(&failFrom{n: 2, err: boom})}, path: "/503", is: boom, open: true},
		"limiter after a failure to connect":  {opts: []Option{base, std(noHost()), WithRateLimiter(&failFrom{n: 2, err: boom})}, want: true, is: boom},
		"context that ended before the first": {opts: []Option{base}, ctx: ended, want: true, is: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := tc.ctx
			if ctx == nil {
				ctx = t.Context()
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/x"+tc.path, strings.NewReader("{}"))
			require.NoError(t, err)
			if tc.path != "" {
				req.URL.Path = tc.path
			}
			c := New(append([]Option{WithRetry(3, time.Millisecond, time.Millisecond)}, tc.opts...)...)
			err = c.Do(req, &struct{}{})
			require.Error(t, err)
			assert.Equal(t, tc.want, NotSent(err), "%v", err)
			assert.Equal(t, tc.want, NotSent(fmt.Errorf("mine: %w", err)))
			assert.Equal(t, tc.open, MayHaveBeenDone(err), "%v", err)
			assert.Equal(t, tc.open, strings.Contains(err.Error(), "may have been done"), "%v", err)
			assert.Equal(t, tc.open, MayHaveBeenDone(fmt.Errorf("mine: %w", err)))
			assert.Equal(t, tc.open, MayHaveBeenDone(errors.Join(boom, err)))
			assert.Equal(t, tc.open, MayHaveBeenDone(fmt.Errorf("%w: %w", err, boom)))
			if tc.is != nil {
				require.ErrorIs(t, err, tc.is)
			}
			// Beside another error the answer is not certain.
			assert.False(t, NotSent(errors.Join(err, boom)))
			assert.False(t, NotSent(fmt.Errorf("%w: %w", err, boom)))
		})
	}
	assert.False(t, NotSent(nil))
	assert.False(t, NotSent(boom))
	assert.False(t, MayHaveBeenDone(nil))
	assert.False(t, MayHaveBeenDone(boom))
}

// The mark changes nothing else about the error.
func TestNotSent_keepsTheError(t *testing.T) {
	c := New(WithBaseURL("https://bank.example"), WithRetry(1, 0, 0),
		WithHTTPClient(&http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: context.DeadlineExceeded}
			},
		}}))
	err := c.Do(postHook(t), nil)
	require.True(t, NotSent(err))
	var op *net.OpError
	require.ErrorAs(t, err, &op)
	var timeout net.Error
	require.ErrorAs(t, err, &timeout)
	assert.True(t, timeout.Timeout())
	top, ok := err.(*url.Error) //nolint:errorlint // the top-level type is what is checked
	require.True(t, ok, "got %T", err)
	assert.Equal(t, "https://bank.example/x", top.URL)
	assert.NotContains(t, err.Error(), "sent")

	// An error that is no timeout does not become a net.Error.
	timeout = nil
	c = New(WithBaseURL("https://bank.example"), WithRateLimiter(&failFrom{n: 1, err: errors.New("boom")}))
	assert.False(t, errors.As(c.Do(postHook(t), nil), &timeout))
}

// An error from inside a call may be of another call, whose answer is not the
// answer for this one.
func TestNotSent_callInsideACall(t *testing.T) {
	other := New(WithBaseURL(closed), WithRetry(1, 0, 0))
	inner := func() error { return other.Do(postHook(t), nil) }
	require.True(t, NotSent(inner()))

	attempts := 0
	c := New(WithBaseURL("https://bank.example"), WithUnsafeRetries(true), WithRetry(3, time.Millisecond, time.Millisecond),
		WithHTTPDoer(answerDoer(http.StatusServiceUnavailable)),
		WithAuth(authFunc(func(*http.Request) error {
			if attempts++; attempts > 1 {
				return fmt.Errorf("token: %w", inner())
			}

			return nil
		})))
	err := c.Do(postHook(t), nil)
	require.ErrorContains(t, err, "token: ")
	assert.False(t, NotSent(err), "the first attempt was answered")

	c = New(WithBaseURL("https://bank.example"), WithRetry(1, 0, 0),
		WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { return nil, inner() })))
	assert.False(t, NotSent(c.Do(postHook(t), nil)), "a transport of the caller's was called")
}

// The context ends while the answer is awaited: the bank has the request.
func TestNotSent_contextEndsAfterSending(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	err := New(WithBaseURL(srv.URL), WithRetry(1, 0, 0)).Do(postHook(t).WithContext(ctx), nil)
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, NotSent(err))
	assert.True(t, MayHaveBeenDone(err))
}

// The first attempt was answered 503, the second one got no connection.
func TestNotSent_laterAttemptWithoutConnection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	var dials atomic.Int32
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials.Add(1) > 1 {
			return nil, &net.OpError{Op: "dial", Err: errors.New("refused")}
		}

		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	err := New(WithBaseURL(srv.URL), WithUnsafeRetries(true), WithRetry(2, time.Millisecond, time.Millisecond),
		WithHTTPClient(&http.Client{Transport: tr})).Do(postHook(t), nil)
	require.ErrorContains(t, err, "refused")
	require.EqualValues(t, 2, dials.Load())
	assert.False(t, NotSent(err))
	assert.True(t, MayHaveBeenDone(err))
}

// A context that has ended ends the call before the transport, after the
// pair of hooks.
func TestDo_contextEndedBeforeTheAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sent, hooks := 0, []error{}
	c := New(WithBaseURL("https://bank.example"), WithRetry(3, time.Millisecond, time.Millisecond),
		WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			sent++

			return nil, errors.New("sent")
		})),
		WithRequestHook(func(*http.Request) { cancel() }),
		WithResponseHook(func(r *http.Response, err error) {
			assert.Nil(t, r)
			hooks = append(hooks, err)
		}))
	err := c.Do(postHook(t).WithContext(ctx), nil)
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, NotSent(err))
	assert.Zero(t, sent)
	require.Len(t, hooks, 1)
	assert.ErrorIs(t, hooks[0], context.Canceled)
}
