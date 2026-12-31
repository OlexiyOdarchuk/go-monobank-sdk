package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

const (
	adoptedURL  = "https://tickets.example/s3cret-old"
	adoptedInto = "https://relay.example/s3cret-ingress"
)

// settingBank has the webhook url, and sets one through a real client.
type settingBank struct {
	adoptionBank
	client *personal.Client
}

func (b *settingBank) SetWebHook(ctx context.Context, uri string) error {
	return b.client.SetWebHook(ctx, uri)
}

type limiterFunc func(context.Context) error

func (f limiterFunc) Wait(ctx context.Context) error { return f(ctx) }

// adoptThrough runs AdoptExisting with a client of opts, on a relay without
// the old webhook and on one that has it already with settings of its own.
func adoptThrough(t *testing.T, ingress, token string, opts func(cancel func()) []monobank.Option,
	check func(t *testing.T, r *Relay, before []storedTarget, err error),
) {
	t.Helper()
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprintf("relay had the target: %v", known), func(t *testing.T) {
			r := newAPIRelay(t, APIOptions{
				IngressURL: ingress, AdminSecret: NewSecret(adminSecret),
				StateFile: filepath.Join(t.TempDir(), "relay.json"),
			})
			fakeTargets(t, r)
			if known {
				require.NoError(t, r.AdoptExisting(t.Context(), &adoptionBank{url: adoptedURL}))
				require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, pathTargets+"/"+r.Targets()[0].ID,
					adminSecret, `{"paused":true,"filter":{"direction":"debit"}}`).Code)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := personal.New(token, opts(cancel)...)
			defer c.Close()
			before := adoptedTargets(r)
			err := r.AdoptExisting(ctx, &settingBank{adoptionBank{url: adoptedURL}, c})
			require.Error(t, err)
			for e := err; e != nil; e = errors.Unwrap(e) {
				for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
					assert.NotContains(t, fmt.Sprintf(format, e), "s3cret")
				}
			}
			held(t, r)
			check(t, r, before, err)
		})
	}
}

func adoptedTargets(r *Relay) []storedTarget {
	var out []storedTarget
	for _, g := range r.registrations(false) {
		out = append(out, g.stored())
	}

	return out
}

// The client refuses the call itself: the bank has the webhook it had.
func TestAdoptionThatWasNotSentIsUndone(t *testing.T) {
	broken := errors.New("limiter of s3cret")
	limiter := func(f limiterFunc) func(func()) []monobank.Option {
		return func(func()) []monobank.Option { return []monobank.Option{monobank.WithRateLimiter(f)} }
	}
	base := func(uri string) func(func()) []monobank.Option {
		return func(func()) []monobank.Option { return []monobank.Option{monobank.WithBaseURL(uri)} }
	}
	for name, tt := range map[string]struct {
		ingress, token string
		opts           func(cancel func()) []monobank.Option
		want           error
		text           string
	}{
		"http ingress": {
			ingress: "http://relay.example/s3cret-ingress", opts: base("https://bank.example"),
			want: personal.ErrInsecureWebHook, text: "webhook address must be https",
		},
		"insecure base URL": {
			opts: base("http://bank.example/s3cret"), want: monobank.ErrInsecureBaseURL, text: "the client refused the request",
		},
		"base URL that cannot be parsed": {
			opts: base("https://bank.example/s3cret%zz"), want: monobank.ErrInvalidURL, text: "the client refused the request",
		},
		"no token": {token: "-", opts: base("https://bank.example"), want: auth.ErrEmptyToken, text: "the client refused the request"},
		"limiter failed": {
			opts: limiter(func(context.Context) error { return broken }), want: broken, text: "the client's rate limiter failed",
		},
		"limiter refused to wait": {
			opts: limiter(func(context.Context) error { return context.DeadlineExceeded }),
			want: context.DeadlineExceeded, text: "the client's rate limiter failed: context deadline exceeded",
		},
		"context ended in the limiter": {
			opts: func(cancel func()) []monobank.Option {
				return limiter(func(ctx context.Context) error {
					cancel()
					<-ctx.Done()

					return ctx.Err()
				})(nil)
			},
			want: context.Canceled, text: "the client's rate limiter failed: context canceled",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ingress, token := tt.ingress, "token"
			if ingress == "" {
				ingress = adoptedInto
			}
			if tt.token == "-" {
				token = ""
			}
			opts := func(cancel func()) []monobank.Option {
				return append(tt.opts(cancel), monobank.WithRoundTripper(roundTripFunc(func(*http.Request) (*http.Response, error) {
					t.Error("the transport was called")

					return nil, errors.New("called")
				})))
			}
			adoptThrough(t, ingress, token, opts, func(t *testing.T, r *Relay, before []storedTarget, err error) {
				t.Helper()
				require.ErrorIs(t, err, tt.want)
				assert.Contains(t, err.Error(), "nothing was sent: ")
				assert.Contains(t, err.Error(), tt.text)
				assert.NotContains(t, err.Error(), "the call failed")
				assert.NotContains(t, err.Error(), "again")
				assert.NotContains(t, err.Error(), "unknown")
				assert.Equal(t, before, adoptedTargets(r))
			})
		})
	}
}

// Once the transport was called, only a 4xx says that the bank kept its
// webhook.
func TestAdoptionOnceTheTransportWasCalled(t *testing.T) {
	connectionRefused := errors.New("connection refused")
	answers := func(status int) func(*testing.T, func()) []monobank.Option {
		return func(t *testing.T, _ func()) []monobank.Option {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, adoptedURL)
			}))
			t.Cleanup(srv.Close)

			return []monobank.Option{monobank.WithBaseURL(srv.URL)}
		}
	}
	transport := func(f func(cancel func(), req *http.Request) error) func(*testing.T, func()) []monobank.Option {
		return func(_ *testing.T, cancel func()) []monobank.Option {
			return []monobank.Option{monobank.WithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return nil, f(cancel, req)
			}))}
		}
	}
	// silent reads the whole request and never answers.
	silent := func(t *testing.T, read func()) string {
		stop := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
			_, _ = io.Copy(io.Discard, req.Body)
			read()
			<-stop
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(func() { close(stop) })

		return srv.URL
	}
	for name, tt := range map[string]struct {
		opts    func(t *testing.T, cancel func()) []monobank.Option
		want    error
		refused bool
	}{
		"400": {opts: answers(http.StatusBadRequest), refused: true},
		"403": {opts: answers(http.StatusForbidden), want: monobank.ErrForbidden, refused: true},
		"429": {opts: answers(http.StatusTooManyRequests), want: monobank.ErrTooManyRequests},
		"500": {opts: answers(http.StatusInternalServerError)},
		"timeout after the request was written": {opts: func(t *testing.T, _ func()) []monobank.Option {
			return []monobank.Option{
				monobank.WithBaseURL(silent(t, func() {})), monobank.WithHTTPClient(&http.Client{Timeout: 200 * time.Millisecond}),
			}
		}, want: context.DeadlineExceeded},
		"context ended after the request was written": {opts: func(t *testing.T, cancel func()) []monobank.Option {
			return []monobank.Option{monobank.WithBaseURL(silent(t, cancel))}
		}, want: context.Canceled},
		"context ended in the transport": {opts: transport(func(cancel func(), req *http.Request) error {
			cancel()

			return req.Context().Err()
		}), want: context.Canceled},
		// A closed test server's port can already belong to another test.
		"connection refused": {opts: transport(func(func(), *http.Request) error {
			return &net.OpError{Op: "dial", Net: "tcp", Err: connectionRefused}
		}), want: connectionRefused},
		"DNS": {opts: transport(func(func(), *http.Request) error {
			return &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "bank.example", IsNotFound: true}}
		})},
		"limiter failed before a retry": {opts: func(t *testing.T, _ func()) []monobank.Option {
			calls := 0

			return append(answers(http.StatusServiceUnavailable)(t, nil), monobank.WithUnsafeRetries(true),
				monobank.WithRetry(2, time.Millisecond, time.Millisecond),
				monobank.WithRateLimiter(limiterFunc(func(context.Context) error {
					if calls++; calls > 1 {
						return errState
					}

					return nil
				})))
		}, want: errState},
	} {
		t.Run(name, func(t *testing.T) {
			adoptThrough(t, adoptedInto, "token",
				func(cancel func()) []monobank.Option { return tt.opts(t, cancel) },
				func(t *testing.T, r *Relay, before []storedTarget, err error) {
					t.Helper()
					if tt.want != nil {
						require.ErrorIs(t, err, tt.want)
					}
					assert.NotContains(t, err.Error(), "nothing was sent")
					checkAdoption(t, r, before, err, tt.refused)
				})
		})
	}
}

// The target could not be removed again: both errors are there.
func TestAdoptionThatWasNotSentReportsAFailedUndo(t *testing.T) {
	r := newAPIRelay(t, APIOptions{
		IngressURL: "http://relay.example/s3cret-ingress", StateFile: filepath.Join(t.TempDir(), "relay.json"),
	})
	fakeTargets(t, r)
	c := personal.New("token", monobank.WithBaseURL("https://bank.example"))
	defer c.Close()
	b := &settingBank{adoptionBank{url: adoptedURL}, c}
	write, writes := r.api.write, 0
	r.api.write = func(path string, data []byte) error {
		if writes++; writes > 1 {
			return errState
		}

		return write(path, data)
	}
	err := r.AdoptExisting(t.Context(), b)
	require.ErrorIs(t, err, personal.ErrInsecureWebHook)
	require.ErrorIs(t, err, errState)
	assert.Contains(t, err.Error(), "nothing was sent")
	assert.NotContains(t, err.Error(), "s3cret")
	assert.Len(t, r.Targets(), 1)
	held(t, r)
}

// Without a webhook at the bank there is no target to undo.
func TestAdoptionThatWasNotSentWithoutAnOldWebhook(t *testing.T) {
	r := newAPIRelay(t, APIOptions{
		IngressURL: "http://relay.example/s3cret-ingress", StateFile: filepath.Join(t.TempDir(), "relay.json"),
	})
	r.api.write = func(string, []byte) error { return errState }
	c := personal.New("token", monobank.WithBaseURL("https://bank.example"))
	defer c.Close()
	err := r.AdoptExisting(t.Context(), &settingBank{adoptionBank{}, c})
	require.ErrorIs(t, err, personal.ErrInsecureWebHook)
	require.NotErrorIs(t, err, errState, "nothing is saved")
	assert.Contains(t, err.Error(), "nothing was sent")
	assert.Empty(t, r.Targets())
}

// A client of the user's own reports nothing, so its errors say nothing
// about what was sent, whatever they are.
func TestAdoptionThroughAClientThatReportsNothing(t *testing.T) {
	for _, cause := range []error{
		errors.New("x"), personal.ErrInsecureWebHook, personal.ErrInvalidWebHook, monobank.ErrInsecureBaseURL,
	} {
		r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
		fakeTargets(t, r)
		err := r.AdoptExisting(t.Context(), &adoptionBank{url: adoptedURL, err: cause})
		require.ErrorIs(t, err, cause)
		assert.Contains(t, err.Error(), "the result is unknown, call AdoptExisting again")
		assert.NotContains(t, err.Error(), "nothing was sent")
		assert.Len(t, r.Targets(), 1)
		held(t, r)
	}
}

// Each call has a tracker of its own: a refusal, or a call that was sent,
// says nothing about the next one.
func TestAdoptionTrackerIsPerCall(t *testing.T) {
	r := newAPIRelay(t, APIOptions{IngressURL: "http://relay.example/hook"})
	fakeTargets(t, r)
	c := personal.New("token", monobank.WithBaseURL("https://bank.example"))
	defer c.Close()
	refused := &settingBank{adoptionBank{url: adoptedURL}, c}
	unknown := &adoptionBank{url: adoptedURL, err: errors.New("x")}
	assert.ErrorContains(t, r.AdoptExisting(t.Context(), refused), "nothing was sent")
	assert.ErrorContains(t, r.AdoptExisting(t.Context(), unknown), "unknown")
	assert.ErrorContains(t, r.AdoptExisting(t.Context(), refused), "nothing was sent")
}

// customBank sets the webhook in a way of its own.
type customBank struct {
	adoptionBank
	set func(ctx context.Context, uri string) error
}

func (b *customBank) SetWebHook(ctx context.Context, uri string) error { return b.set(ctx, uri) }

// A client may use the SDK's one next to a request it sends by itself. What
// the SDK's client says of its own call counts only for the error of that
// call.
func TestAdoptionReportBelongsToTheReturnedError(t *testing.T) {
	errSpent, errTimeout := errors.New("limiter: spent"), errors.New("own request: timeout")
	limited := personal.New("token", monobank.WithBaseURL("https://bank.example"),
		monobank.WithRateLimiter(limiterFunc(func(context.Context) error { return errSpent })))
	defer limited.Close()
	for name, tt := range map[string]struct {
		set     func(ctx context.Context, uri string) error
		want    error
		notSent bool
	}{
		"sent by itself, then the check is refused": {set: func(ctx context.Context, _ string) error {
			_, err := limited.ClientInfo(ctx)
			assert.ErrorIs(t, err, errSpent)

			return errTimeout
		}, want: errTimeout},
		"refused, then sent by itself": {set: func(ctx context.Context, uri string) error {
			assert.ErrorIs(t, limited.SetWebHook(ctx, uri), errSpent)

			return errTimeout
		}, want: errTimeout},
		"the cause is hidden": {set: func(ctx context.Context, uri string) error {
			return fmt.Errorf("set: %v", limited.SetWebHook(ctx, uri)) //nolint:errorlint // hides it on purpose
		}},
		"the refusal is returned": {set: limited.SetWebHook, want: errSpent, notSent: true},
		"the refusal is wrapped": {set: func(ctx context.Context, uri string) error {
			return fmt.Errorf("set: %w", limited.SetWebHook(ctx, uri))
		}, want: errSpent, notSent: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
			fakeTargets(t, r)
			err := r.AdoptExisting(t.Context(), &customBank{adoptionBank{url: adoptedURL}, tt.set})
			require.Error(t, err)
			if tt.want != nil {
				require.ErrorIs(t, err, tt.want)
			}
			held(t, r)
			if tt.notSent {
				assert.ErrorContains(t, err, "nothing was sent: the client's rate limiter failed")
				assert.Empty(t, r.Targets())

				return
			}
			assert.ErrorContains(t, err, "the result is unknown")
			assert.NotContains(t, err.Error(), "nothing was sent")
			assert.Len(t, r.Targets(), 1)
		})
	}
}

// uncomparableError cannot be compared with ==: its type can, its value
// panics.
type uncomparableError struct{ detail any }

func (uncomparableError) Error() string { return "limiter: spent" }

// The errors of the SDK's call and of a request sent by another path are
// told apart although errors.Is takes one for the other, or panics.
func TestAdoptionReportIsMatchedByIdentity(t *testing.T) {
	own := errors.New("own request: reset")
	stop := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer silent.Close()
	defer close(stop)
	timedOut := func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, silent.URL, http.NoBody)
		require.NoError(t, err)
		resp, err := (&http.Client{Timeout: 50 * time.Millisecond}).Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}

		return err
	}
	for name, tt := range map[string]struct {
		limiter error
		after   func(ctx context.Context, refusal error) error
	}{
		"joined": {errors.New("limiter: spent"), func(_ context.Context, refusal error) error {
			return errors.Join(refusal, own)
		}},
		"two causes": {errors.New("limiter: spent"), func(_ context.Context, refusal error) error {
			return fmt.Errorf("%w, then %w", refusal, own)
		}},
		"an Is method": {monobank.ErrTooManyRequests, func(context.Context, error) error {
			return &monobank.APIError{StatusCode: http.StatusTooManyRequests}
		}},
		"a timeout of http.Client": {context.DeadlineExceeded, func(ctx context.Context, _ error) error {
			return timedOut(ctx)
		}},
		"not comparable": {uncomparableError{[]int{1}}, func(context.Context, error) error {
			return uncomparableError{[]int{1}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := personal.New("token", monobank.WithBaseURL("https://bank.example"),
				monobank.WithRateLimiter(limiterFunc(func(context.Context) error { return tt.limiter })))
			defer c.Close()
			r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
			fakeTargets(t, r)
			err := r.AdoptExisting(t.Context(), &customBank{adoptionBank{url: adoptedURL},
				func(ctx context.Context, uri string) error { return tt.after(ctx, c.SetWebHook(ctx, uri)) }})
			assert.ErrorContains(t, err, "the result is unknown")
			assert.Len(t, r.Targets(), 1)
			held(t, r)
		})
	}
}

// One client reads the bank's webhook and sets it: that the read was sent
// says nothing about the call that sets it.
func TestAdoptionReadThatWasSentAndSetThatWasNot(t *testing.T) {
	var gets, posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			posts.Add(1)
		}
		gets.Add(1)
		_, _ = io.WriteString(w, `{"clientId":"c1","webHookUrl":"`+adoptedURL+`"}`)
	}))
	defer srv.Close()
	r := newAPIRelay(t, APIOptions{
		IngressURL: "http://relay.example/s3cret-ingress", StateFile: filepath.Join(t.TempDir(), "relay.json"),
	})
	fakeTargets(t, r)
	c := personal.New("token", monobank.WithBaseURL(srv.URL))
	defer c.Close()
	err := r.AdoptExisting(t.Context(), c)
	require.ErrorIs(t, err, personal.ErrInsecureWebHook)
	assert.ErrorContains(t, err, "nothing was sent")
	assert.Empty(t, r.Targets())
	held(t, r)
	assert.EqualValues(t, 1, gets.Load())
	assert.Zero(t, posts.Load())
}

// A 4xx is a refusal only when no earlier attempt of the same call may have
// taken effect: the bank may have switched on that one.
func TestAdoptionRefusedAfterAnEarlierAttempt(t *testing.T) {
	const reset = 0 // the connection breaks once the request was read
	for name, tt := range map[string]struct {
		answers []int
		opts    []monobank.Option // besides three attempts
		sent    int
		refused bool
	}{
		"400":                         {answers: []int{400}, sent: 1, refused: true},
		"500, 400":                    {answers: []int{500, 400}, sent: 2},
		"503, 403":                    {answers: []int{503, 403}, sent: 2},
		"429, 400":                    {answers: []int{429, 400}, sent: 2},
		"502, 429, 400":               {answers: []int{502, 429, 400}, sent: 3},
		"429, 502, 400":               {answers: []int{429, 502, 400}, sent: 3},
		"408 is not retried":          {answers: []int{408, 400}, sent: 1},
		"a reset is not retried":      {answers: []int{reset, 400}, sent: 1},
		"500, 400 without the option": {answers: []int{500, 400}, opts: []monobank.Option{monobank.WithUnsafeRetries(false)}, sent: 1},
		"400 without the option":      {answers: []int{400}, opts: []monobank.Option{monobank.WithUnsafeRetries(false)}, sent: 1, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			var sent atomic.Int32
			opts := func(func()) []monobank.Option {
				sent.Store(0)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					_, _ = io.Copy(io.Discard, req.Body)
					status := tt.answers[int(sent.Add(1))-1]
					if status == reset {
						panic(http.ErrAbortHandler)
					}
					w.WriteHeader(status)
				}))
				t.Cleanup(srv.Close)

				return append([]monobank.Option{
					monobank.WithBaseURL(srv.URL), monobank.WithUnsafeRetries(true),
					monobank.WithRetry(3, time.Millisecond, time.Millisecond),
				}, tt.opts...)
			}
			adoptThrough(t, adoptedInto, "token", opts, func(t *testing.T, r *Relay, before []storedTarget, err error) {
				t.Helper()
				assert.EqualValues(t, tt.sent, sent.Load())
				if last := tt.answers[tt.sent-1]; last != reset {
					api, ok := errors.AsType[*monobank.APIError](err)
					require.True(t, ok)
					assert.Equal(t, last, api.StatusCode, "the last answer is still the one returned")
				}
				checkAdoption(t, r, before, err, tt.refused)
			})
		})
	}
}

// checkAdoption checks that a failed adoption was undone, or that its target
// stayed because the result is unknown.
func checkAdoption(t *testing.T, r *Relay, before []storedTarget, err error, refused bool) {
	t.Helper()
	if refused {
		assert.NotContains(t, err.Error(), "unknown")
		assert.Equal(t, before, adoptedTargets(r))

		return
	}
	assert.Contains(t, err.Error(), "the result is unknown, call AdoptExisting again")
	after := adoptedTargets(r)
	require.Len(t, after, 1)
	assert.False(t, after[0].Paused, "adopted, whatever it was before")
}

// A client of the user's may repeat the call by itself; the attempts that
// the SDK's client made with the relay's ctx count together.
func TestAdoptionRefusedInAClientThatRepeats(t *testing.T) {
	const reset = 0
	for name, tt := range map[string]struct {
		answers []int // of the POSTs
		read    bool  // a read with the same ctx before them
		refused bool
	}{
		"refused twice":              {answers: []int{400, 403}, refused: true},
		"reset, then refused":        {answers: []int{reset, 400}},
		"408, then refused":          {answers: []int{408, 400}},
		"set, then refused":          {answers: []int{200, 400}},
		"read, then refused":         {answers: []int{400}, read: true, refused: true},
		"read, 500 and then refused": {answers: []int{500, 400}, read: true},
	} {
		t.Run(name, func(t *testing.T) {
			sent := 0
			c := personal.New("token", monobank.WithRoundTripper(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"clientId":"c1"}`))}, nil
				}
				status := tt.answers[sent]
				sent++
				if status == reset {
					return nil, errors.New("reset")
				}

				return &http.Response{StatusCode: status, Body: http.NoBody}, nil
			})))
			defer c.Close()
			r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
			fakeTargets(t, r)
			err := r.AdoptExisting(t.Context(), &customBank{adoptionBank{url: adoptedURL}, func(ctx context.Context, uri string) error {
				if tt.read {
					_, err := c.ClientInfo(ctx)
					assert.NoError(t, err)
				}
				var err error
				for range tt.answers {
					err = c.SetWebHook(ctx, uri)
				}

				return err
			}})
			require.Error(t, err)
			assert.Equal(t, len(tt.answers), sent)
			checkAdoption(t, r, nil, err, tt.refused)
		})
	}
}
