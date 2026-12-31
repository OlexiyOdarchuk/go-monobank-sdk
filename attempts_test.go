package monobank

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/limitkey"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
)

// localBase is where the clients of these tests point; their doers send
// nothing.
const localBase = "http://127.0.0.1:1"

// closing counts how often it is closed.
type closing struct {
	io.Reader
	n *atomic.Int32
}

func (c closing) Close() error { c.n.Add(1); return nil }

// panicLog is a log handler that panics on the message msg.
type panicLog struct {
	slog.Handler
	msg string
}

func (p panicLog) Handle(_ context.Context, r slog.Record) error {
	if r.Message == p.msg {
		panic(p.msg)
	}

	return nil
}

func (panicLog) Enabled(context.Context, slog.Level) bool { return true }

// A panic of the application's code closes the bodies on its way out.
func TestDo_panicClosesTheBodies(t *testing.T) {
	logs := func(msg string) Option {
		return WithLogger(slog.New(panicLog{Handler: slog.DiscardHandler, msg: msg}))
	}
	for name, tc := range map[string]struct {
		opt      Option
		answered bool
	}{
		"response hook":      {WithResponseHook(func(*http.Response, error) { panic("hook") }), true},
		"log of the answer":  {logs("monobank: http response"), true},
		"request hook":       {WithRequestHook(func(*http.Request) { panic("hook") }), false},
		"log of the request": {logs("monobank: sending request"), false},
	} {
		t.Run(name, func(t *testing.T) {
			var request, response atomic.Int32
			c := New(WithBaseURL(localBase), tc.opt, WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				_ = r.Body.Close()

				return &http.Response{StatusCode: http.StatusOK, Body: closing{strings.NewReader("{}"), &response}, Request: r}, nil
			})))
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/x", strings.NewReader("{}"))
			require.NoError(t, err)
			req.GetBody = func() (io.ReadCloser, error) { return closing{strings.NewReader("{}"), &request}, nil }
			assert.Panics(t, func() { _ = c.Do(req, nil) })
			assert.EqualValues(t, 1, request.Load(), "request body")
			want := int32(0)
			if tc.answered {
				want = 1
			}
			assert.Equal(t, want, response.Load(), "response body")
		})
	}
}

// A response hook that reads the body and puts another one in its place.
func TestDo_closesTheBodyThatAHookPut(t *testing.T) {
	var first, second atomic.Int32
	c := New(WithBaseURL(localBase), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: closing{strings.NewReader("{}"), &first}, Request: r}, nil
	})), WithResponseHook(func(r *http.Response, _ error) {
		_ = r.Body.Close()
		r.Body = closing{strings.NewReader("{}"), &second}
	}))
	require.NoError(t, c.Do(getReq(t), nil))
	assert.EqualValues(t, 1, first.Load())
	assert.EqualValues(t, 1, second.Load())
}

// What a hook does to the request of one attempt is not in the next one.
func TestDo_everyAttemptStartsFromTheCall(t *testing.T) {
	type ctxKey struct{}
	type seen struct {
		id, token, trailer []string
		host, url, body    string
		length             int64
		value              any
	}
	var got []seen
	doer := doerFunc(func(r *http.Request) (*http.Response, error) {
		b, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		got = append(got, seen{
			r.Header["X-Id"], r.Header["X-Token"], r.Trailer["X-End"], r.Host, r.URL.String(), string(b),
			r.ContentLength, r.Context().Value(ctxKey{}),
		})
		status := http.StatusServiceUnavailable
		if len(got) == 3 {
			status = http.StatusOK
		}

		return &http.Response{StatusCode: status, Body: http.NoBody, Request: r}, nil
	})
	c := New(WithBaseURL(localBase+"/mono"), WithHTTPDoer(doer), WithRetry(3, 1, 1), WithAuth(stubAuth{token: "tok"}),
		WithRequestHook(func(r *http.Request) {
			assert.Equal(t, []string{"call"}, r.Header["X-Id"])
			assert.Nil(t, r.Context().Value(ctxKey{}))
			r.Header.Add("X-Id", "hook")
			r.Trailer.Add("X-End", "hook")
			r.URL.RawQuery += "&hook=1"
			if r.Host == "call.example" {
				r.Host = "hook.example"
			}
			*r = *r.WithContext(context.WithValue(r.Context(), ctxKey{}, "hook"))
		}))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "/x?a=1", strings.NewReader(`{"a":1}`))
	require.NoError(t, err)
	req.Header.Set("X-Id", "call")
	req.Trailer = http.Header{"X-End": {"call"}}
	req.Host = "call.example"
	require.NoError(t, c.Do(req, nil))

	want := seen{
		[]string{"call", "hook"}, []string{"tok"}, []string{"call", "hook"},
		"hook.example", localBase + "/mono/x?a=1&hook=1", `{"a":1}`, 7, "hook",
	}
	assert.Equal(t, []seen{want, want, want}, got)
	assert.Equal(t, http.Header{"X-Id": {"call"}}, req.Header, "the caller's request stays as it was")
	assert.Equal(t, "/x?a=1", req.URL.String())
	assert.Equal(t, "call.example", req.Host)
}

// The headers of the authorizer stay for the call: one that sets an id if there
// is none gives every attempt the same id. Those of a hook do not.
func TestDo_authorizerSeesItsHeadersAgain(t *testing.T) {
	var got []http.Header
	n := 0
	id := func() string { n++; return strconv.Itoa(n) }
	setOnce := func(r *http.Request, name string) {
		if r.Header.Get(name) == "" {
			r.Header.Set(name, id())
		}
	}
	c := New(WithBaseURL(localBase), WithRetry(3, 1, 1),
		WithAuth(authFunc(func(r *http.Request) error { setOnce(r, "X-Auth"); return nil })),
		WithRequestHook(func(r *http.Request) { setOnce(r, "X-Hook"); r.Header.Del("Accept") }),
		WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			got = append(got, r.Header.Clone())
			r.Header.Set("X-Auth", "transport")

			return nil, io.ErrUnexpectedEOF
		})))
	req := getReq(t)
	require.Error(t, c.Do(req, nil))
	require.Len(t, got, 3)
	for i, h := range got {
		assert.Equal(t, "1", h.Get("X-Auth"))
		assert.Equal(t, strconv.Itoa(i+2), h.Get("X-Hook"))
	}
	assert.Empty(t, req.Header)
}

// A body of an unknown reader is read once and sent with its length.
func TestDo_lengthOfABufferedBody(t *testing.T) {
	var lengths []int64
	c := New(WithBaseURL(localBase), WithRetry(2, 1, 1), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		lengths = append(lengths, r.ContentLength)

		return nil, io.ErrUnexpectedEOF
	})))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, "/x", io.NopCloser(strings.NewReader(`{"a":1}`)))
	require.NoError(t, err)
	req.Header.Set("Idempotency-Key", "k1")
	require.Error(t, c.Do(req, nil))
	assert.Equal(t, []int64{7, 7}, lengths)
}

// A time limit that a hook sets ends its attempt and not the call.
func TestDo_timeLimitOfAHookIsForOneAttempt(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sent.Add(1) == 1 {
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	var cancels []context.CancelFunc
	c := New(WithBaseURL(srv.URL), WithRetry(3, 1, 1), WithRequestHook(func(r *http.Request) {
		limit := time.Minute
		if len(cancels) == 0 {
			limit = 50 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(r.Context(), limit)
		cancels = append(cancels, cancel)
		*r = *r.WithContext(ctx)
	}))
	require.NoError(t, c.Do(getReq(t), nil))
	assert.EqualValues(t, 2, sent.Load())
	for _, cancel := range cancels {
		cancel()
	}
}

// The marks of a call hold for each of its attempts, whatever a hook does.
func TestDo_marksHoldForEveryAttempt(t *testing.T) {
	sent, waits := 0, []string(nil)
	c := New(WithBaseURL(localBase), WithRetry(3, 1, 1),
		WithRequestHook(func(r *http.Request) { *r = *r.WithContext(context.WithValue(r.Context(), t, 1)) }),
		WithRateLimiter(ctxLimiter(func(ctx context.Context) error {
			waits = append(waits, limiterKeyFrom(ctx))

			return nil
		})),
		WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { sent++; return nil, io.ErrUnexpectedEOF })))
	read, err := http.NewRequestWithContext(limitkey.With(t.Context(), "route"), http.MethodPost, "/x", strings.NewReader("{}"))
	require.NoError(t, err)
	readpost.Mark(read)
	err = c.Do(read, nil)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.NotContains(t, err.Error(), mayBeDoneNote)
	assert.Equal(t, 3, sent)
	assert.Equal(t, []string{"route", "route", "route"}, waits)

	sent = 0
	require.Error(t, c.Do(getReq(t).WithContext(noretry.With(t.Context())), nil))
	assert.Equal(t, 1, sent)
}

type ctxLimiter func(context.Context) error

func (f ctxLimiter) Wait(ctx context.Context) error { return f(ctx) }

// A next attempt that cannot be prepared gives its reason and the answer
// before it.
func TestDo_failureToPrepareKeepsTheAnswer(t *testing.T) {
	down := errors.New("down")
	for name, tc := range map[string]struct {
		opt    Option
		body   bool
		reason error
	}{
		"authorizer": {WithAuth(authFunc(second(down))), false, down},
		"body":       {WithRetry(3, 1, 1), true, down},
		"header": {WithRequestHook(func() func(r *http.Request) {
			fail := second(down)

			return func(r *http.Request) {
				if fail(r) != nil {
					r.Header.Set("X-Id", "\n")
				}
			}
		}()), false, nil},
		"context of a hook": {WithRequestHook(func() func(r *http.Request) {
			fail := second(down)

			return func(r *http.Request) {
				if fail(r) != nil {
					ctx, cancel := context.WithCancel(r.Context())
					cancel()
					*r = *r.WithContext(ctx)
				}
			}
		}()), false, context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			sent := 0
			c := New(WithBaseURL(localBase), WithRetry(3, 1, 1), tc.opt, WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				sent++

				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody, Request: r}, nil
			})))
			req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "/x", strings.NewReader("{}"))
			require.NoError(t, err)
			if tc.body {
				fail := second(down)
				req.GetBody = func() (io.ReadCloser, error) { return http.NoBody, fail(nil) }
			}
			err = c.Do(req, nil)
			assert.Equal(t, 1, sent)
			if tc.reason != nil {
				require.ErrorIs(t, err, tc.reason)
			}
			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
			assert.Contains(t, err.Error(), " while preparing to retry: DELETE ")
			assert.Equal(t, 1, strings.Count(err.Error(), mayBeDoneNote), err.Error())
			assert.False(t, NotSent(err))
		})
	}
}

// second returns a function that fails with err from its second call on.
func second(err error) func(*http.Request) error {
	n := 0

	return func(*http.Request) error {
		if n++; n > 1 {
			return err
		}

		return nil
	}
}

func TestDo_failureToPrepareTheFirstAttempt(t *testing.T) {
	down := errors.New("down")
	c := New(WithBaseURL(localBase), WithHTTPDoer(doerOnly{}), WithAuth(authFunc(func(*http.Request) error { return down })))
	err := c.Do(getReq(t), nil)
	require.EqualError(t, err, "SetAuth: down")
	require.ErrorIs(t, err, down)
	assert.True(t, NotSent(err))
}

func TestDo_answersWithoutABody(t *testing.T) {
	c := New(WithBaseURL(localBase), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK}, nil
	})), WithResponseHook(func(r *http.Response, _ error) {
		assert.NotNil(t, r.Body)
	}))
	require.NoError(t, c.Do(getReq(t), nil))
	var v struct{}
	require.ErrorIs(t, c.Do(getReq(t), &v), ErrEmptyResponse)
}

func TestDo_noAnswerAndNoError(t *testing.T) {
	sent, hooked := 0, 0
	c := New(WithBaseURL(localBase), WithRetry(2, 1, 1), WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
		sent++

		return nil, nil //nolint:nilnil // what is tested
	})), WithResponseHook(func(r *http.Response, err error) {
		hooked++
		assert.Nil(t, r)
		assert.Error(t, err)
	}))
	err := c.Do(getReq(t), nil)
	require.ErrorContains(t, err, "neither a response nor an error")
	assert.False(t, NotSent(err))
	assert.Equal(t, 2, sent, "as after a failure of the network")
	assert.Equal(t, 2, hooked)
}

func TestDo_requestWithoutAURL(t *testing.T) {
	var closed atomic.Int32
	c := New(WithBaseURL(localBase), WithHTTPDoer(doerOnly{}))
	err := c.Do(&http.Request{Method: http.MethodPost, Body: closing{strings.NewReader("{}"), &closed}}, nil)
	require.ErrorIs(t, err, ErrInvalidURL)
	assert.True(t, NotSent(err))
	assert.EqualValues(t, 1, closed.Load())
}

// The caller's body is closed whatever ends the call, and not before the last
// attempt: GetBody may give the same one again.
func TestDo_closesTheRequestBody(t *testing.T) {
	down := errors.New("down")
	ok := answerDoer(http.StatusOK)
	for name, tc := range map[string]struct {
		opts   []Option
		target string
		header string
		noBase bool
		want   error
	}{
		"option error":       {opts: []Option{WithBaseURL("ftp//")}, want: ErrInvalidURL},
		"user agent":         {opts: []Option{WithUserAgent("\n")}, want: ErrInvalidUserAgent},
		"no base URL":        {noBase: true, want: ErrInvalidURL},
		"target with a host": {target: "https://bank.example/x", want: ErrInvalidURL},
		"header":             {header: "\n"},
		"token":              {opts: []Option{WithAuth(onlyToken{down})}, want: down},
		"limiter":            {opts: []Option{WithRateLimiter(ctxLimiter(func(context.Context) error { return down }))}, want: down},
		"authorizer":         {opts: []Option{WithAuth(authFunc(func(*http.Request) error { return down }))}, want: down},
		"success":            {},
	} {
		for _, reopen := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", GetBody"}[reopen], func(t *testing.T) {
				c := New(append([]Option{WithBaseURL(localBase), WithHTTPDoer(ok)}, tc.opts...)...)
				if tc.noBase {
					c.baseURL = nil
				}
				var closed, attempt atomic.Int32
				target := "/x"
				if tc.target != "" {
					target = tc.target
				}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, closing{strings.NewReader("{}"), &closed})
				require.NoError(t, err)
				if reopen {
					req.GetBody = func() (io.ReadCloser, error) {
						assert.Zero(t, closed.Load())

						return closing{strings.NewReader("{}"), &attempt}, nil
					}
				}
				if tc.header != "" {
					req.Header.Set("X-Id", tc.header)
				}
				err = c.Do(req, nil)
				switch {
				case name == "success":
					require.NoError(t, err)
				case tc.want != nil:
					require.ErrorIs(t, err, tc.want)
				default:
					require.Error(t, err)
				}
				assert.EqualValues(t, 1, closed.Load())
				if reopen && name == "authorizer" {
					assert.EqualValues(t, 1, attempt.Load(), "the body of the attempt")
				}
			})
		}
	}
}

// onlyToken is an authorizer that is asked before the call begins.
type onlyToken struct{ err error }

func (o onlyToken) SetAuth(*http.Request) error { return o.err }
func (onlyToken) OnlySetsToken()                {}

// Do can be given the same request again.
func TestDo_sameRequestAgain(t *testing.T) {
	var bodies []string
	c := New(WithBaseURL(localBase), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		bodies = append(bodies, b.String())

		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
	})))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/x", strings.NewReader("{}"))
	require.NoError(t, err)
	require.NoError(t, c.Do(req, nil))
	require.NoError(t, c.Do(req, nil))
	assert.Equal(t, []string{"{}", "{}"}, bodies)
}
