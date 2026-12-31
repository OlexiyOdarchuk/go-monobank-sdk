package business

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// newRetryingClient serves the statuses in order, one per request, and
// retries transient failures.
func newRetryingClient(t *testing.T, statuses ...int) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1))
		status := statuses[min(n, len(statuses))-1]
		w.WriteHeader(status)
		if status >= http.StatusBadRequest {
			_, _ = w.Write([]byte(`{"errorDescription":"x"}`))
		}
	}))
	t.Cleanup(srv.Close)
	c := New("t", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond))

	return c, &calls
}

type deleteCall struct {
	name string
	ok   int // the success status
	call func(context.Context, *Client) error
}

var singleDeletes = []deleteCall{
	{"DeleteContact", http.StatusOK, func(ctx context.Context, c *Client) error {
		return c.DeleteContact(ctx, testContactID)
	}},
	{"DeletePayslips", http.StatusNoContent, func(ctx context.Context, c *Client) error {
		return c.DeletePayslips(ctx, &DeletePayslipsRequest{Period: "2026-01", Identifications: []string{"1"}})
	}},
	{"DeleteImport", http.StatusNoContent, func(ctx context.Context, c *Client) error {
		return c.DeleteImport(ctx, "2026-01")
	}},
}

// B9: the first attempt was applied, a proxy answered 502, and the
// retry found nothing to delete. That is the delete succeeding.
func TestDelete_retried404IsSuccess(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := newRetryingClient(t, http.StatusBadGateway, http.StatusNotFound)
			require.NoError(t, tc.call(context.Background(), c))
			assert.Equal(t, int32(2), calls.Load())
		})
	}
}

// A 404 on the first attempt is still an error: nothing was deleted by
// this call.
func TestDelete_first404IsError(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := newRetryingClient(t, http.StatusNotFound)
			err := tc.call(context.Background(), c)
			assert.ErrorIs(t, err, monobank.ErrNotFound)
			assert.NotErrorIs(t, err, ErrOutcomeUnknown)
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}

func TestDelete_retriedSuccess(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := newRetryingClient(t, http.StatusServiceUnavailable, tc.ok)
			require.NoError(t, tc.call(context.Background(), c))
			assert.Equal(t, int32(2), calls.Load())
		})
	}
}

// Other errors after a retry are passed on as they are.
func TestDelete_retriedOtherErrorIsKept(t *testing.T) {
	for _, tc := range singleDeletes {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newRetryingClient(t, http.StatusBadGateway, http.StatusBadRequest)
			err := tc.call(context.Background(), c)
			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		})
	}
}

// B9, batch: a 404 on the retry may mean the first attempt deleted the
// contacts or that an id never existed, so the caller is told the
// outcome is unknown rather than given a plain 404 or a success.
func TestDeleteContactsBatch_retried404IsUnknown(t *testing.T) {
	c, calls := newRetryingClient(t, http.StatusGatewayTimeout, http.StatusNotFound)
	err := c.DeleteContactsBatch(context.Background(), []string{testContactID, testContactID2})
	assert.ErrorIs(t, err, ErrOutcomeUnknown)
	assert.ErrorIs(t, err, monobank.ErrNotFound, "the bank's answer is kept")
	var apiErr *monobank.APIError
	assert.True(t, errors.As(err, &apiErr))
	assert.Equal(t, int32(2), calls.Load())
}

func TestDeleteContactsBatch_first404IsNotFound(t *testing.T) {
	c, _ := newRetryingClient(t, http.StatusNotFound)
	err := c.DeleteContactsBatch(context.Background(), []string{testContactID})
	assert.ErrorIs(t, err, monobank.ErrNotFound)
	assert.NotErrorIs(t, err, ErrOutcomeUnknown)
}

// The body of a retried batch delete is sent again in full.
func TestDeleteContactsBatch_retrySendsBody(t *testing.T) {
	var bodies []string
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 128)
		n, _ := r.Body.Read(buf)
		bodies = append(bodies, string(buf[:n]))
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)

			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	c := New("t", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond))

	require.NoError(t, c.DeleteContactsBatch(context.Background(), []string{testContactID, testContactID2}))
	require.Len(t, bodies, 2)
	assert.Equal(t, `{"ids":["`+testContactID+`","`+testContactID2+`"]}`, bodies[0])
	assert.Equal(t, bodies[0], bodies[1])
}

// getBodyDoer reads the request body through GetBody before sending,
// as a body-logging doer or one that follows a 307 does.
type getBodyDoer struct{ next *http.Client }

func (d getBodyDoer) Do(r *http.Request) (*http.Response, error) {
	if r.GetBody != nil {
		if b, err := r.GetBody(); err == nil {
			_, _ = io.Copy(io.Discard, b)
			_ = b.Close()
		}
	}

	return d.next.Do(r)
}

// A 404 on the only attempt must stay an error whatever else touches
// the request: a caller's hook or doer that calls GetBody does not make
// it a repeated attempt.
func TestDelete_single404WithGetBodyReaders(t *testing.T) {
	readBody := func(r *http.Request) {
		if r.GetBody != nil {
			if b, err := r.GetBody(); err == nil {
				_, _ = io.Copy(io.Discard, b)
				_ = b.Close()
			}
		}
	}
	calls := append(slices.Clone(singleDeletes), deleteCall{"DeleteContactsBatch", http.StatusOK,
		func(ctx context.Context, c *Client) error {
			return c.DeleteContactsBatch(ctx, []string{testContactID})
		}})
	for _, tc := range calls {
		for name, opt := range map[string]func(*http.Client) monobank.Option{
			"hook": func(*http.Client) monobank.Option { return monobank.WithRequestHook(readBody) },
			"doer": func(hc *http.Client) monobank.Option { return monobank.WithHTTPDoer(getBodyDoer{hc}) },
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				var n atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					n.Add(1)
					w.WriteHeader(http.StatusNotFound)
				}))
				t.Cleanup(srv.Close)
				c := New("t", monobank.WithBaseURL(srv.URL), opt(srv.Client()))

				err := tc.call(context.Background(), c)
				assert.ErrorIs(t, err, monobank.ErrNotFound)
				assert.NotErrorIs(t, err, ErrOutcomeUnknown)
				assert.Equal(t, int32(1), n.Load())
			})
		}
	}
}

// The attempt counter composes with a request hook the caller
// installed: both run, and a retried 404 is still success.
func TestDelete_retried404WithCallerHook(t *testing.T) {
	var hookCalls atomic.Int32
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)

			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	c := New("t", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(3, time.Millisecond, time.Millisecond),
		monobank.WithRequestHook(func(*http.Request) { hookCalls.Add(1) }))

	require.NoError(t, c.DeleteContact(context.Background(), testContactID))
	assert.Equal(t, int32(2), hookCalls.Load(), "the caller's hook still runs on every attempt")
}

// An attempt that could not connect deleted nothing, so the 404 of the next
// one is the bank's answer to the only DELETE it got.
func TestDelete_404AfterNoConnectionIsError(t *testing.T) {
	batch := func(ctx context.Context, c *Client) error {
		return c.DeleteContactsBatch(ctx, []string{"8c8df0a5-4d2f-4b7e-9d9e-0b5e2c6f2a11"})
	}
	calls := map[string]func(context.Context, *Client) error{"batch": batch}
	for _, tc := range singleDeletes {
		calls[tc.name] = tc.call
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			var served, dials atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				served.Add(1)
				w.WriteHeader(http.StatusNotFound)
			}))
			defer srv.Close()
			tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if dials.Add(1) == 1 {
					return nil, errors.New("connection refused")
				}

				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}}
			defer tr.CloseIdleConnections()
			c := New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(&http.Client{Transport: tr}),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond))

			err := call(context.Background(), c)

			require.ErrorIs(t, err, monobank.ErrNotFound)
			require.NotErrorIs(t, err, ErrOutcomeUnknown)
			assert.EqualValues(t, 1, served.Load())
		})
	}
}

// A call that a request hook makes with the context of the delete is not an
// attempt of the delete.
func TestDelete_hookWithACallOfItsOwn(t *testing.T) {
	refused := New("t", monobank.WithRetry(3, time.Millisecond, time.Millisecond), monobank.WithHTTPClient(&http.Client{
		Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("connection refused")
		}},
	}))
	answered, _ := newRetryingClient(t, http.StatusOK)
	for name, other := range map[string]*Client{"answered": answered, "refused": refused} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				statuses []int
				gone     bool
			}{{[]int{http.StatusNotFound}, false}, {[]int{http.StatusBadGateway, http.StatusNotFound}, true}} {
				c, _ := newRetryingClient(t, tc.statuses...)
				c.c.ChainRequestHook(func(r *http.Request) {
					_, _ = other.Accounts(r.Context())
				})
				err := c.DeleteContact(t.Context(), testContactID)
				if tc.gone {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, monobank.ErrNotFound)
				}
			}
		})
	}
}

// repeatBank answers the first DELETE with 502, or first if it is not zero,
// and the repeat with status and body.
func repeatBank(t *testing.T, first, status int, body string) *Client {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(first)

			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	return New("t", monobank.WithBaseURL(srv.URL), monobank.WithRetry(3, time.Millisecond, time.Millisecond))
}

// The rules of 2026-12-30 for a 4xx on a repeated delete.
func TestDelete_repeatRefused(t *testing.T) {
	batch := deleteCall{"DeleteContactsBatch", http.StatusOK, func(ctx context.Context, c *Client) error {
		return c.DeleteContactsBatch(ctx, []string{testContactID})
	}}
	for _, tc := range append([]deleteCall{batch}, singleDeletes...) {
		for _, r := range []struct {
			first, status int
			body          string
			done, unknown bool
		}{
			{502, 404, `{}`, tc.name != batch.name, tc.name == batch.name},
			{502, 404, ``, tc.name != batch.name, tc.name == batch.name},
			{502, 404, `<html>`, false, true},
			{502, 400, `{}`, false, true},
			{502, 409, `{}`, false, true},
			{429, 404, `{}`, false, false},
			{429, 404, `<html>`, false, false},
			{429, 400, `{}`, false, false},
		} {
			err := tc.call(t.Context(), repeatBank(t, r.first, r.status, r.body))
			if r.done {
				assert.NoError(t, err, "%s %v", tc.name, r)

				continue
			}
			var api *monobank.APIError
			require.ErrorAs(t, err, &api, "%s %v", tc.name, r)
			assert.Equal(t, r.status, api.StatusCode)
			assert.Equal(t, r.unknown, errors.Is(err, ErrOutcomeUnknown), "%s %v: %v", tc.name, r, err)
			assert.Equal(t, r.unknown, monobank.MayHaveBeenDone(err), "%s %v: %v", tc.name, r, err)
		}
	}
}
