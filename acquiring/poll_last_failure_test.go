package acquiring_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// 501 and 505 end the polling like a 4xx: the answer would be the same. The
// other 5xx are waited out.
func TestPollInvoice_statusThatEndsIt(t *testing.T) {
	for status, ends := range map[int]bool{500: false, 501: true, 502: false, 503: false, 504: false, 505: true, 599: false} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cli, at := pollClient(reply{body: processingAnswer}, reply{status: status}, reply{body: invoiceAnswer})
				inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: time.Minute})
				require.NotNil(t, inv)
				if !ends {
					require.NoError(t, err)
					assert.Len(t, *at, 3)

					return
				}
				requireAPIStatus(t, err, status)
				require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
				assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
				assert.Len(t, *at, 2)
			})
		})
	}
}

func requireAPIStatus(t *testing.T, err error, status int) {
	t.Helper()
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, status, apiErr.StatusCode)
}

// The polls are at 0, 2, 4 s; the context ends at 3 s, between two of them.
// The deadline is hidden from the poll, or it would not begin the pause.
func TestPollInvoice_contextEndsBetweenPolls(t *testing.T) {
	ok, down := reply{body: processingAnswer}, reply{status: 503}
	for name, tc := range map[string]struct {
		replies []reply
		failed  bool
	}{
		"after a failure":                              {[]reply{ok, down}, true},
		"after a success that followed a failure":      {[]reply{down, ok}, false},
		"after two successes":                          {[]reply{ok, ok}, false},
		"after two failures, the last one is reported": {[]reply{{status: 500}, down}, true},
	} {
		for _, end := range []error{context.Canceled, context.DeadlineExceeded} {
			t.Run(name+", "+end.Error(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					cli, at := pollClient(tc.replies...)
					ctx := newEndingContext(t, 3*time.Second, end)
					inv, err := cli.PollInvoice(ctx, "p2_x", acquiring.PollOptions{Interval: pollInterval})
					require.ErrorIs(t, err, end)
					assert.Equal(t, end == context.DeadlineExceeded, errors.Is(err, acquiring.ErrPollTimeout)) //nolint:errorlint // one of two
					assert.Len(t, *at, 2)
					var apiErr *monobank.APIError
					if tc.failed {
						requireAPIStatus(t, err, http.StatusServiceUnavailable)
					} else {
						assert.False(t, errors.As(err, &apiErr), "%v", err)
					}
					if tc.replies[0].body != "" || tc.replies[1].body != "" {
						require.NotNil(t, inv)
						assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
					}
				})
			})
		}
	}
}

// The next poll had begun: the failure before it is the last thing known of
// the bank.
func TestPollInvoice_contextEndsDuringThePollAfterAFailure(t *testing.T) {
	for _, end := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(end.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := newEndingContext(t, 3*time.Second, end)
				polls := 0
				cli := acquiring.New("tok", monobank.WithRetry(1, 0, 0), monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
					if polls++; polls == 1 {
						return &http.Response{StatusCode: 503, Header: http.Header{}, Body: http.NoBody}, nil
					}
					<-r.Context().Done()

					return nil, r.Context().Err()
				})))
				_, err := cli.PollInvoice(ctx, "p2_x", acquiring.PollOptions{Interval: pollInterval})
				require.ErrorIs(t, err, end)
				requireAPIStatus(t, err, http.StatusServiceUnavailable)
				assert.Equal(t, end == context.DeadlineExceeded, errors.Is(err, acquiring.ErrPollTimeout)) //nolint:errorlint // one of two
			})
		})
	}
}

// Without a failure the error of a cancelled context is what it was.
func TestPollInvoice_cancelWithoutFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(3*time.Second, cancel)
		cli, _ := pollClient(reply{body: processingAnswer})
		_, err := cli.PollInvoice(ctx, "p2_x", acquiring.PollOptions{Interval: pollInterval})
		assert.Equal(t, context.Canceled, err)
	})
}

// endingContext ends with err after a while and does not tell its deadline.
type endingContext struct {
	context.Context
	done chan struct{}
	err  error
}

func newEndingContext(t *testing.T, after time.Duration, err error) context.Context {
	t.Helper()
	c := &endingContext{Context: t.Context(), done: make(chan struct{}), err: err}
	time.AfterFunc(after, func() { close(c.done) })

	return c
}

func (c *endingContext) Done() <-chan struct{} { return c.done }

func (c *endingContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

// The limiter ends the polling before the deadline does, and the failure of
// the poll before is not lost either.
func TestPollInvoice_limiterRefusesAfterAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := acquiring.New("tok", monobank.WithRetry(1, 0, 0),
			monobank.WithRateLimiter(&failingLimiter{allow: 1, err: errPastDeadline}),
			monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 503, Header: http.Header{}, Body: http.NoBody}, nil
			})))
		_, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: pollInterval, Timeout: time.Minute})
		require.ErrorIs(t, err, acquiring.ErrPollTimeout)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, errPastDeadline)
		requireAPIStatus(t, err, http.StatusServiceUnavailable)
	})
}
