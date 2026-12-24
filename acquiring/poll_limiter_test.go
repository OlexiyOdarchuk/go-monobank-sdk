package acquiring_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// failingLimiter lets allow requests through and then returns err at
// once, while the context is still live, as *rate.Limiter does when the
// next token comes after the deadline.
type failingLimiter struct {
	allow int
	err   error
}

func (l *failingLimiter) Wait(context.Context) error {
	if l.allow > 0 {
		l.allow--
		return nil
	}

	return l.err
}

// What golang.org/x/time/rate returns; the SDK does not import it.
var errPastDeadline = errors.New("rate: Wait(n=1) would exceed context deadline")

func TestPollInvoice_limiterRefusalKeepsLastStatus(t *testing.T) {
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/status",
		monobanktest.JSON(`{"invoiceId":"p2_x","status":"processing","amount":4200,"ccy":980}`))
	cli := acquiring.New("tok", srv.Option(),
		monobank.WithRateLimiter(&failingLimiter{allow: 1, err: errPastDeadline}))

	inv, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{
		Interval: 10 * time.Millisecond,
		Timeout:  time.Minute,
	})
	require.ErrorIs(t, err, acquiring.ErrPollTimeout)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, err, errPastDeadline)
	require.NotNil(t, inv)
	assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
}

func TestPollInvoice_limiterRefusesFirstPoll(t *testing.T) {
	cli := acquiring.New("tok", monobanktest.NewServer(t).Option(),
		monobank.WithRateLimiter(&failingLimiter{err: errPastDeadline}))

	// The deadline is the caller's here, not PollOptions.Timeout.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	inv, err := cli.PollInvoice(ctx, "p2_x", acquiring.PollOptions{})
	require.ErrorIs(t, err, acquiring.ErrPollTimeout)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, ctx.Err(), "the answer must not wait for the deadline")
	assert.Nil(t, inv)
}

func TestPollInvoice_otherLimiterErrorIsNotTimeout(t *testing.T) {
	for _, tc := range []struct {
		err     error
		timeout time.Duration
	}{
		{errors.New("rate: Wait(n=1) exceeds limiter's burst 0"), time.Minute},
		{errors.New("limiter backend is down"), time.Minute},
		{errors.New("quota(1) would exceed context deadline"), time.Minute},
		// No deadline of the poll's own: the limiter refused because of
		// some other one.
		{errPastDeadline, 0},
	} {
		cli := acquiring.New("tok", monobanktest.NewServer(t).Option(),
			monobank.WithRateLimiter(&failingLimiter{err: tc.err}))

		inv, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{
			Timeout: tc.timeout,
		})
		require.ErrorIs(t, err, tc.err)
		require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
		assert.Nil(t, inv)
	}
}

// The refusal is recognized when it comes before a retry too, where the
// client reports it together with the bank's last answer.
func TestPollInvoice_limiterRefusesRetry(t *testing.T) {
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/status", monobanktest.Error(503, "down"))
	cli := acquiring.New("tok", srv.Option(),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond),
		monobank.WithRateLimiter(&failingLimiter{allow: 1, err: errPastDeadline}))

	_, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
	require.ErrorIs(t, err, acquiring.ErrPollTimeout)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorIs(t, err, errPastDeadline)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 503, apiErr.StatusCode)
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// So is the client's own refusal of a retry pause the deadline would cut
// short: the poll ran out of time, and the last status is kept.
func TestPollInvoice_retryPausePastDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		cli := acquiring.New("tok", monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			rec := httptest.NewRecorder()
			if calls == 1 {
				_, _ = rec.WriteString(`{"invoiceId":"p2_x","status":"processing","amount":4200,"ccy":980}`)
			} else {
				rec.Header().Set("Retry-After", "20")
				rec.WriteHeader(http.StatusTooManyRequests)
			}

			return rec.Result(), nil
		})))

		inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Interval: time.Second, Timeout: 10 * time.Second})
		require.ErrorIs(t, err, acquiring.ErrPollTimeout)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, err, monobank.ErrTooManyRequests)
		require.NotNil(t, inv)
		assert.Equal(t, acquiring.InvoiceProcessing, inv.Status)
	})
}

// A request that timed out by the HTTP client's own limit is not the end
// of the poll: its deadline is still ahead.
func TestPollInvoice_requestTimeoutIsNotPollTimeout(t *testing.T) {
	cli := acquiring.New("tok", monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})))

	_, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
}

// A caller's limiter may wrap *rate.Limiter and add its own words.
func TestPollInvoice_wrappedLimiterRefusal(t *testing.T) {
	cli := acquiring.New("tok", monobanktest.NewServer(t).Option(),
		monobank.WithRateLimiter(&failingLimiter{err: fmt.Errorf("bank limiter: %w", errPastDeadline)}))

	_, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
	require.ErrorIs(t, err, acquiring.ErrPollTimeout)
	require.ErrorIs(t, err, errPastDeadline)
}

// An answer that ends the poll is not a timeout, whatever time is left.
func TestPollInvoice_refusalWithTimeoutSet(t *testing.T) {
	srv := monobanktest.NewServer(t)
	srv.Handle(http.MethodGet, "/api/merchant/invoice/status", monobanktest.Error(403, "no"))
	cli := acquiring.New("tok", srv.Option())

	_, err := cli.PollInvoice(context.Background(), "p2_x", acquiring.PollOptions{Timeout: time.Minute})
	require.ErrorIs(t, err, monobank.ErrForbidden)
	require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
}

// A limiter that failed by a deadline of its own, a lost backend for
// example, says nothing about the poll's deadline, before a retry either.
func TestPollInvoice_limiterOwnDeadlineIsNotPollTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cli := acquiring.New("tok",
			monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusServiceUnavailable)

				return rec.Result(), nil
			})),
			monobank.WithRateLimiter(&failingLimiter{allow: 1, err: fmt.Errorf("redis: %w", context.DeadlineExceeded)}))

		inv, err := cli.PollInvoice(t.Context(), "p2_x", acquiring.PollOptions{Timeout: time.Hour})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotErrorIs(t, err, acquiring.ErrPollTimeout)
		var apiErr *monobank.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, 503, apiErr.StatusCode)
		assert.Nil(t, inv)
	})
}
