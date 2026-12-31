package monobank

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
)

// answersInTurn answers with each status in turn, 0 for no answer.
func answersInTurn(statuses ...int) doerFunc {
	return func(r *http.Request) (*http.Response, error) {
		status := statuses[0]
		statuses = statuses[1:]
		if status == 0 {
			return nil, io.ErrUnexpectedEOF
		}

		return &http.Response{StatusCode: status, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
}

// What an application sends with Do is a read or a write by its method: GET,
// HEAD and OPTIONS ask for no change. The answers are those of #676.
func TestMayHaveBeenDone_ownRequests(t *testing.T) {
	key := http.Header{"Idempotency-Key": {"k"}}
	for name, tc := range map[string]struct {
		method   string
		header   http.Header
		mark     func(*http.Request)
		statuses []int
		want     bool
	}{
		"GET, lost":                        {method: http.MethodGet, statuses: []int{0, 0}},
		"no method, lost":                  {method: "", statuses: []int{0}},
		"no method, 502":                   {method: "", statuses: []int{502}},
		"HEAD, 502":                        {method: http.MethodHead, statuses: []int{502, 502}},
		"OPTIONS, lost, then a 400":        {method: http.MethodOptions, statuses: []int{0, 400}},
		"POST that reads":                  {method: http.MethodPost, mark: readpost.Mark, statuses: []int{502, 0}},
		"POST, lost":                       {method: http.MethodPost, statuses: []int{0}, want: true},
		"POST, 400":                        {method: http.MethodPost, statuses: []int{400}},
		"POST, 429":                        {method: http.MethodPost, statuses: []int{429}},
		"POST, 202":                        {method: http.MethodPost, statuses: []int{202}, want: true},
		"POST, 408":                        {method: http.MethodPost, statuses: []int{408}, want: true},
		"POST, 101":                        {method: http.MethodPost, statuses: []int{101}, want: true},
		"POST, 304":                        {method: http.MethodPost, statuses: []int{304}, want: true},
		"POST, 600":                        {method: http.MethodPost, statuses: []int{600}, want: true},
		"POST, 999":                        {method: http.MethodPost, statuses: []int{999}, want: true},
		"PUT, 500, then a 101":             {method: http.MethodPut, statuses: []int{500, 101}, want: true},
		"PUT, 500, then a 600":             {method: http.MethodPut, statuses: []int{500, 600}, want: true},
		"PUT, 502, then a 400":             {method: http.MethodPut, statuses: []int{502, 400}, want: true},
		"DELETE, 502, then a 404":          {method: http.MethodDelete, statuses: []int{502, 404}, want: true},
		"PATCH with a key, lost, then 409": {method: http.MethodPatch, header: key, statuses: []int{0, 409}, want: true},
		"POST with a key, 429, then a 400": {method: http.MethodPost, header: key, statuses: []int{429, 400}},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, "/x", http.NoBody)
		require.NoError(t, err)
		for k, v := range tc.header {
			req.Header[k] = v
		}
		req.Method = tc.method // NewRequest turns an empty one into GET
		if tc.mark != nil {
			tc.mark(req)
		}
		err = New(WithRetry(2, 1, 1), WithHTTPDoer(answersInTurn(tc.statuses...))).Do(req, nil)
		require.Error(t, err, name)
		assert.Equal(t, tc.want, MayHaveBeenDone(err), "%s: %v", name, err)
		assert.Equal(t, tc.want, strings.Contains(err.Error(), "may have been done"), "%s: %v", name, err)
		assert.False(t, NotSent(err), name)
	}
}

// A context that ends in a wait: before the first attempt nothing was sent,
// after one that may have been carried out the outcome is open.
func TestMayHaveBeenDone_contextEndsInAWait(t *testing.T) {
	for name, tc := range map[string]struct {
		statuses   []int
		rate       time.Duration // a slot of the limiter, 0 for none
		pause      time.Duration // before the first retry, at least a half of it, then twice as long
		sent, open bool
	}{
		"first in the queue":         {rate: time.Hour},
		"queue after a 503":          {statuses: []int{503}, rate: time.Hour, pause: 1, sent: true, open: true},
		"queue after a 429":          {statuses: []int{429}, rate: time.Hour, pause: 1, sent: true},
		"pause after a 503":          {statuses: []int{503}, pause: time.Hour, sent: true, open: true},
		"pause after a 429":          {statuses: []int{429}, pause: time.Hour, sent: true},
		"pause after a lost and 429": {statuses: []int{0, 429}, pause: 2 * time.Second, sent: true, open: true},
	} {
		for _, deadline := range []bool{false, true} { // else canceled
			synctest.Test(t, func(t *testing.T) {
				opts := []Option{WithUnsafeRetries(true), WithRetry(5, tc.pause, time.Hour), WithHTTPDoer(answersInTurn(tc.statuses...))}
				if tc.rate > 0 {
					l := NewLimiter(tc.rate, 1)
					if !tc.sent {
						require.NoError(t, l.Wait(t.Context()))
					}
					opts = append(opts, WithRateLimiter(l))
				}
				ctx, cancel := context.WithCancel(t.Context())
				if deadline {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 2500*time.Millisecond)
				} else {
					time.AfterFunc(2500*time.Millisecond, cancel)
				}
				defer cancel()
				req := postHook(t).WithContext(ctx)
				req.Header.Set("Idempotency-Key", "k")
				err := New(opts...).Do(req, nil)
				want := context.Canceled
				if deadline {
					want = context.DeadlineExceeded
				}
				require.ErrorIs(t, err, want, name)
				assert.Equal(t, tc.open, MayHaveBeenDone(err), "%s: %v", name, err)
				assert.Equal(t, tc.open, strings.Contains(err.Error(), "may have been done"), "%s: %v", name, err)
				assert.Equal(t, !tc.sent, NotSent(err), "%s: %v", name, err)
			})
		}
	}
}

// The text leaves it to a caller that gave a Writer, who sees what came; the
// function does not.
func TestMayHaveBeenDone_answerIntoAWriter(t *testing.T) {
	broken := doerFunc(func(r *http.Request) (*http.Response, error) {
		body := io.MultiReader(strings.NewReader(`{"a":`), &failFrom{err: io.ErrUnexpectedEOF})

		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: io.NopCloser(body)}, nil
	})
	for method, want := range map[string]bool{http.MethodPost: true, http.MethodGet: false} {
		req, err := http.NewRequestWithContext(t.Context(), method, "/x", http.NoBody)
		require.NoError(t, err)
		err = New(WithRetry(1, 0, 0), WithHTTPDoer(broken)).Do(req, new(bytes.Buffer))
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		assert.NotContains(t, err.Error(), "may have been done")
		assert.Equal(t, want, MayHaveBeenDone(err), method)
	}

	// The first answer was lost, and that of the repeat is a refusal, which
	// the caller expects and which breaks off.
	for _, first := range []int{0, http.StatusTooManyRequests} {
		sent := 0
		c := New(WithRetry(2, 1, 1), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			if sent++; sent == 1 {
				return answersInTurn(first)(r)
			}
			resp, err := broken(r)
			resp.StatusCode = http.StatusNotFound

			return resp, err
		})))
		req := postHook(t)
		req.Header.Set("Idempotency-Key", "k")
		err := c.Do(req, new(bytes.Buffer), http.StatusNotFound)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		assert.Equal(t, 2, sent)
		assert.Equal(t, first == 0, MayHaveBeenDone(err), "first %d: %v", first, err)
	}
}

// A read whose transport or authorizer failed in a write of its own is still a
// read.
func TestMayHaveBeenDone_callInsideACall(t *testing.T) {
	inner := func() error {
		return New(WithRetry(1, 0, 0), WithHTTPDoer(answersInTurn(502))).Do(postHook(t), nil)
	}
	require.True(t, MayHaveBeenDone(inner()))
	for name, opt := range map[string]Option{
		"transport": WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) { return nil, inner() })),
		"authorizer": WithAuth(authFunc(func(*http.Request) error {
			return fmt.Errorf("token: %w", inner())
		})),
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
		require.NoError(t, err)
		err = New(WithRetry(1, 0, 0), WithBaseURL("https://bank.example"), opt).Do(req, nil)
		var answer *APIError
		require.True(t, errors.As(err, &answer), name)
		assert.False(t, MayHaveBeenDone(err), "%s: %v", name, err)
	}
}
