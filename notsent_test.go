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

func (f *failFrom) Wait(context.Context) error   { return f.next() }
func (f *failFrom) SetAuth(*http.Request) error  { return f.next() }
func (f *failFrom) Read([]byte) (int, error)     { return 0, f.err }
func (f *failFrom) body() (io.ReadCloser, error) { return nil, f.err }

func postHook(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/x", strings.NewReader("{}"))
	require.NoError(t, err)

	return req
}

// Every return before the transport is called says that nothing was sent.
func TestDo_marksWhatWasNotSent(t *testing.T) {
	boom := errors.New("boom")
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	const refused, limiter = "the client refused the request", "the client's rate limiter failed"
	for name, tc := range map[string]struct {
		opts []Option
		edit func(c *Client, req *http.Request) *http.Request
		want error
		why  string
	}{
		"insecure base URL": {opts: []Option{WithBaseURL("http://bank.example")}, want: ErrInsecureBaseURL, why: refused},
		"base URL that cannot be parsed": {
			opts: []Option{WithBaseURL("https://bank.example/%zz")}, want: ErrInvalidURL, why: refused,
		},
		"no base URL": {want: ErrInvalidURL, why: refused, edit: func(c *Client, req *http.Request) *http.Request {
			c.baseURL = nil

			return req
		}},
		"no request": {want: ErrEmptyRequest, why: refused, edit: func(*Client, *http.Request) *http.Request { return nil }},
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
		"limiter":    {opts: []Option{WithRateLimiter(&failFrom{n: 1, err: boom})}, want: boom, why: limiter},
		"context that ended in the limiter": {
			opts: []Option{WithRateLimiter(NewLimiter(time.Hour, 1))}, want: context.Canceled, why: limiter,
			edit: func(_ *Client, req *http.Request) *http.Request { return req.WithContext(ended) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			c := New(append(tc.opts, WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
				calls++

				return nil, errors.New("must not be called")
			})))...)
			req := postHook(t)
			if tc.edit != nil {
				req = tc.edit(&c, req)
			}
			err := c.Do(req, nil)
			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			why, ok := notsent.Reason(err)
			assert.True(t, ok)
			assert.Equal(t, tc.why, why)
			assert.Zero(t, calls)
		})
	}
}

// Once the transport was called, by the first attempt too, no error says
// that nothing was sent, whatever it is.
func TestDo_doesNotMarkOnceTheTransportWasCalled(t *testing.T) {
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
		"mark of a call made by the transport": {doer: func(*http.Request) (*http.Response, error) {
			return nil, refusing.Do(nil, nil)
		}, want: ErrInsecureBaseURL},
	} {
		t.Run(name, func(t *testing.T) {
			c := New(append(tc.opts, WithHTTPDoer(tc.doer))...)
			err := c.Do(postHook(t), tc.out)
			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			_, ok := notsent.Reason(err)
			assert.False(t, ok)
		})
	}
}
