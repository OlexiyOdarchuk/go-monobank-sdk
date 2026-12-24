package monobank

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

// failFrom is a limiter and an authorizer whose n-th call and later fail.
type failFrom struct {
	n, calls int
	err      error
}

func (f *failFrom) next() error {
	if f.calls++; f.calls >= f.n {
		return f.err
	}

	return nil
}

func (f *failFrom) Wait(context.Context) error  { return f.next() }
func (f *failFrom) SetAuth(*http.Request) error { return f.next() }

// authFunc is an authorizer.
type authFunc func(*http.Request) error

func (f authFunc) SetAuth(req *http.Request) error { return f(req) }

func (f *failFrom) Read([]byte) (int, error)     { return 0, f.err }
func (f *failFrom) body() (io.ReadCloser, error) { return nil, f.err }

func postHook(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/x", strings.NewReader("{}"))
	require.NoError(t, err)

	return req
}

// Every return before the transport is called says that nothing was sent.
func TestDo_reportsWhatWasNotSent(t *testing.T) {
	boom := errors.New("boom")
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	const refused, limiter = "the client refused the request", "the client's rate limiter failed"
	for name, tc := range map[string]struct {
		opts []Option
		edit func(c *Client, req *http.Request) *http.Request
		want error
		same bool // Do returns want itself
		why  string
	}{
		"insecure base URL": {opts: []Option{WithBaseURL("http://bank.example")}, want: ErrInsecureBaseURL, why: refused},
		"base URL that cannot be parsed": {
			opts: []Option{WithBaseURL("https://bank.example/%zz")}, want: ErrInvalidURL, why: refused,
		},
		"no base URL": {want: ErrInvalidURL, same: true, why: refused, edit: func(c *Client, req *http.Request) *http.Request {
			c.baseURL = nil

			return req
		}},
		"absolute URL": {want: ErrInvalidURL, why: refused, edit: func(_ *Client, req *http.Request) *http.Request {
			req.URL.Scheme, req.URL.Host = "https", "other.example"

			return req
		}},
		"request URL that cannot be parsed": {why: refused, edit: func(_ *Client, req *http.Request) *http.Request {
			req.URL = &url.URL{Opaque: "%zz"}

			return req
		}},
		"body that cannot be read": {want: boom, why: refused, edit: func(_ *Client, req *http.Request) *http.Request {
			req.Body, req.GetBody = io.NopCloser(&failFrom{err: boom}), nil

			return req
		}},
		"body that cannot be reopened": {want: boom, why: refused, edit: func(_ *Client, req *http.Request) *http.Request {
			req.GetBody = (&failFrom{err: boom}).body

			return req
		}},
		"authorizer": {opts: []Option{WithAuth(&failFrom{n: 1, err: boom})}, want: boom, why: refused},
		"authorizer that drops the context": {opts: []Option{WithAuth(authFunc(func(req *http.Request) error {
			*req = *req.WithContext(context.Background())

			return boom
		}))}, want: boom, why: refused},
		"limiter": {opts: []Option{WithRateLimiter(&failFrom{n: 1, err: boom})}, want: boom, same: true, why: limiter},
		"context that ended in the limiter": {
			opts: []Option{WithRateLimiter(NewLimiter(time.Hour, 1))}, want: context.Canceled, same: true, why: limiter,
			edit: func(_ *Client, req *http.Request) *http.Request { return req.WithContext(ended) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			c := New(append(tc.opts, WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
				calls++

				return nil, errors.New("must not be called")
			})))...)
			// Do changes the request it is given, so each call has its own.
			request := func() *http.Request {
				req := postHook(t)
				if tc.edit != nil {
					req = tc.edit(&c, req)
				}

				return req
			}
			plain := c.Do(request(), nil)
			req := request()
			ctx, tracker := notsent.Track(req.Context())
			err := c.Do(req.WithContext(ctx), nil)
			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			if tc.same {
				assert.True(t, err == tc.want, "the error itself, not one around it") //nolint:errorlint // identity is the point
			}
			assert.Equal(t, plain, err, "a tracker does not change the error")
			why, ok := tracker.NotSent(err)
			assert.True(t, ok)
			assert.Equal(t, tc.why, why)
			assert.Zero(t, calls)
		})
	}
}

// Once the transport was called, by the first attempt too, no error says
// that nothing was sent, whatever it is.
func TestDo_reportsNothingOnceTheTransportWasCalled(t *testing.T) {
	boom := errors.New("boom")
	status := func(code int) doerFunc {
		return func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{"))}, nil
		}
	}
	fails := func(err error) doerFunc {
		return func(*http.Request) (*http.Response, error) { return nil, err }
	}
	retried := []Option{WithUnsafeRetries(true), WithRetry(3, time.Millisecond, time.Millisecond)}
	refusing := New(WithBaseURL("http://bank.example"))
	for name, tc := range map[string]struct {
		doer doerFunc
		opts []Option
		want error
		out  any
	}{
		"DNS":               {doer: fails(&net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host"}})},
		"canceled":          {doer: fails(context.Canceled), want: context.Canceled},
		"deadline":          {doer: fails(context.DeadlineExceeded), want: context.DeadlineExceeded},
		"400":               {doer: status(http.StatusBadRequest)},
		"503":               {doer: status(http.StatusServiceUnavailable)},
		"body not decoded":  {doer: status(http.StatusOK), out: &struct{}{}},
		"limiter, retry":    {doer: status(503), opts: append(retried, WithRateLimiter(&failFrom{n: 2, err: boom})), want: boom},
		"authorizer, retry": {doer: status(503), opts: append(retried, WithAuth(&failFrom{n: 2, err: boom})), want: boom},
		"refusal of a call made by the transport": {doer: func(req *http.Request) (*http.Response, error) {
			return nil, refusing.Do(req.Clone(req.Context()), nil)
		}, want: ErrInsecureBaseURL},
		"request hook that drops the context": {
			doer: fails(boom), want: boom,
			opts: []Option{WithRequestHook(func(req *http.Request) { *req = *req.WithContext(context.Background()) })},
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := New(append(tc.opts, WithHTTPDoer(tc.doer))...)
			req := postHook(t)
			ctx, tracker := notsent.Track(req.Context())
			err := c.Do(req.WithContext(ctx), tc.out)
			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			_, ok := tracker.NotSent(err)
			assert.False(t, ok)
		})
	}
}

// Without a request there is no context to report to; the error is as ever.
func TestDo_noRequest(t *testing.T) {
	c := New()
	assert.True(t, c.Do(nil, nil) == ErrEmptyRequest) //nolint:errorlint // identity is the point
	c = New(WithBaseURL("http://bank.example"))
	assert.True(t, c.Do(nil, nil) == c.optErr) //nolint:errorlint // identity is the point
}

func TestDo_successReportsNothing(t *testing.T) {
	c := New(WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})))
	req := postHook(t)
	ctx, tracker := notsent.Track(req.Context())
	err := c.Do(req.WithContext(ctx), nil)
	require.NoError(t, err)
	_, ok := tracker.NotSent(err)
	assert.False(t, ok)
}

// A client of the caller's may call Do twice for one operation. The first
// call was sent, also when a hook took its context away, so a refusal of
// the second one does not say that nothing was.
func TestDo_refusalAfterACallThatWasSent(t *testing.T) {
	ctx, tracker := notsent.Track(t.Context())
	sends := New(
		WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("reset") })),
		WithRequestHook(func(req *http.Request) { *req = *req.WithContext(context.Background()) }),
	)
	require.Error(t, sends.Do(postHook(t).WithContext(ctx), nil))
	refuses := New(WithBaseURL("http://bank.example"))
	err := refuses.Do(postHook(t).WithContext(ctx), nil)
	require.ErrorIs(t, err, ErrInsecureBaseURL)
	_, ok := tracker.NotSent(err)
	assert.False(t, ok)
}

// What each attempt says about the call as a whole, and that the error of
// the last one stays as it is without a tracker.
func TestDo_reportsAttemptsThatMayHaveTakenEffect(t *testing.T) {
	boom := errors.New("boom")
	const fails = 0
	dropsContext := WithRequestHook(func(req *http.Request) { *req = *req.WithContext(context.Background()) })
	for name, tc := range map[string]struct {
		method   string // POST by default
		statuses []int
		opts     []Option
		sent     int
		want     bool
	}{
		"200":                     {statuses: []int{200}, sent: 1, want: true},
		"302":                     {statuses: []int{302}, sent: 1, want: true},
		"400":                     {statuses: []int{400}, sent: 1},
		"408":                     {statuses: []int{408}, sent: 1, want: true},
		"transport error":         {statuses: []int{fails}, sent: 1, want: true},
		"500, 400":                {statuses: []int{500, 400}, sent: 2, want: true},
		"429, 400":                {statuses: []int{429, 400}, sent: 2, want: true},
		"500, 400, hook":          {statuses: []int{500, 400}, opts: []Option{dropsContext}, sent: 2, want: true},
		"PATCH, 500, 400":         {method: http.MethodPatch, statuses: []int{500, 400}, sent: 2, want: true},
		"PUT, 500, 400":           {method: http.MethodPut, statuses: []int{500, 400}, sent: 2, want: true},
		"DELETE, 500, 400":        {method: http.MethodDelete, statuses: []int{500, 400}, sent: 2, want: true},
		"GET, 500, 400":           {method: http.MethodGet, statuses: []int{500, 400}, sent: 2},
		"HEAD, 200":               {method: http.MethodHead, statuses: []int{200}, sent: 1},
		"OPTIONS, 200":            {method: http.MethodOptions, statuses: []int{200}, sent: 1},
		"refused before the send": {opts: []Option{WithAuth(&failFrom{n: 1, err: &APIError{StatusCode: 500}})}},
	} {
		t.Run(name, func(t *testing.T) {
			sent := 0
			c := New(append([]Option{
				WithUnsafeRetries(true), WithRetry(3, time.Millisecond, time.Millisecond),
				WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
					status := tc.statuses[sent]
					sent++
					if status == fails {
						return nil, boom
					}

					return &http.Response{StatusCode: status, Body: http.NoBody}, nil
				})),
			}, tc.opts...)...)
			request := func() *http.Request {
				req := postHook(t)
				if tc.method != "" {
					req.Method = tc.method
				}

				return req
			}
			plain := c.Do(request(), nil)
			assert.Equal(t, tc.sent, sent)
			sent = 0
			req := request()
			ctx, tracker := notsent.Track(req.Context())
			err := c.Do(req.WithContext(ctx), nil)
			assert.Equal(t, plain, err, "a tracker does not change the error")
			assert.Equal(t, tc.sent, sent)
			assert.Equal(t, tc.want, tracker.Unsettled())
		})
	}
}
