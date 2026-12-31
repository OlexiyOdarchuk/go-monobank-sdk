package openbanking

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// deleteCase is one of the two DELETE methods, with the status body
// that means the DELETE took effect and one that means it did not.
type deleteCase struct {
	name       string
	statusPath string
	done       string // status body after a successful DELETE
	live       string // status body of a resource the DELETE did not touch
	call       func(context.Context, *Client) error
}

var deleteCases = []deleteCase{
	{
		name:       "CancelPayment",
		statusPath: "/ext/v2/payments/credit-transfers/p1/status",
		done:       `{"transactionStatus":"CANC"}`,
		live:       `{"transactionStatus":"ACSC"}`,
		call: func(ctx context.Context, c *Client) error {
			return c.CancelPayment(ctx, CreditTransfers, "p1")
		},
	},
	{
		name:       "RevokeConsent",
		statusPath: "/ext/v2/consents/account-access/c1/status",
		done:       `{"consentStatus":"terminatedByTpp"}`,
		live:       `{"consentStatus":"valid"}`,
		call: func(ctx context.Context, c *Client) error {
			return c.RevokeConsent(ctx, "c1")
		},
	},
}

// fakeBank answers DELETEs from deletes in order (the last one
// repeats) and status reads with statusCode and statusBody.
type fakeBank struct {
	mu          sync.Mutex
	deletes     []int
	deleteCalls int
	statusCalls int
	statusCode  int
	statusBody  string
}

func (f *fakeBank) serve(t *testing.T, statusPath string, extra ...func(*http.Client) monobank.Option) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			code := f.deletes[min(f.deleteCalls, len(f.deletes)-1)]
			f.deleteCalls++
			w.WriteHeader(code)
			if code >= 400 {
				_, _ = io.WriteString(w, `{"tppMessages":[{"category":"ERROR","code":"FORMAT_ERROR"}]}`)
			}
		case r.Method == http.MethodGet && r.URL.Path == statusPath:
			f.statusCalls++
			w.WriteHeader(f.statusCode)
			_, _ = io.WriteString(w, f.statusBody)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	opts := make([]monobank.Option, 0, 3+len(extra))
	opts = append(opts,
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(2, time.Millisecond, time.Millisecond),
	)
	for _, o := range extra {
		opts = append(opts, o(srv.Client()))
	}
	cli := New(opts...)
	t.Cleanup(func() { _ = cli.Close() })

	return cli
}

// O4: the first DELETE was applied, a gateway answered 502, and the
// retry was refused because the resource was already cancelled. The
// status read shows the DELETE took effect, so the call succeeds.
func TestDelete_retried4xxButDoneIsSuccess(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{
				deletes:    []int{http.StatusBadGateway, http.StatusBadRequest},
				statusCode: http.StatusOK, statusBody: tc.done,
			}
			cli := f.serve(t, tc.statusPath)

			require.NoError(t, tc.call(context.Background(), cli))
			assert.Equal(t, 2, f.deleteCalls)
			assert.Equal(t, 1, f.statusCalls)
		})
	}
}

// The status read shows the resource untouched: the bank's 4xx is the
// answer, without ErrOutcomeUnknown.
func TestDelete_retried4xxNotDoneKeepsError(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{
				deletes:    []int{http.StatusBadGateway, http.StatusBadRequest},
				statusCode: http.StatusOK, statusBody: tc.live,
			}
			cli := f.serve(t, tc.statusPath)

			err := tc.call(context.Background(), cli)
			assertStatusError(t, err, http.StatusBadRequest)
			assert.NotErrorIs(t, err, ErrOutcomeUnknown)
		})
	}
}

// The status read fails: nobody knows whether the DELETE took effect,
// and the error says so while keeping both answers inspectable.
func TestDelete_retried4xxStatusReadFailsIsUnknown(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{
				deletes:    []int{http.StatusBadGateway, http.StatusBadRequest},
				statusCode: http.StatusInternalServerError, statusBody: `{}`,
			}
			cli := f.serve(t, tc.statusPath)

			err := tc.call(context.Background(), cli)
			require.ErrorIs(t, err, ErrOutcomeUnknown)
			assert.True(t, monobank.MayHaveBeenDone(err))
			var apiErr *monobank.APIError
			require.True(t, errors.As(err, &apiErr))
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode, "the DELETE's answer comes first")
			assert.Contains(t, err.Error(), "status read")
		})
	}
}

// A 4xx on the only attempt is the bank refusing; nothing is read back.
func TestDelete_first4xxIsError(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{deletes: []int{http.StatusBadRequest}, statusCode: http.StatusOK, statusBody: tc.done}
			cli := f.serve(t, tc.statusPath)

			err := tc.call(context.Background(), cli)
			assertStatusError(t, err, http.StatusBadRequest)
			assert.Equal(t, 1, f.deleteCalls)
			assert.Equal(t, 0, f.statusCalls)
		})
	}
}

// A retry that succeeds needs no status read.
func TestDelete_retriedSuccess(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{deletes: []int{http.StatusBadGateway, http.StatusNoContent}}
			cli := f.serve(t, tc.statusPath)

			require.NoError(t, tc.call(context.Background(), cli))
			assert.Equal(t, 0, f.statusCalls)
		})
	}
}

// Retries exhausted on 5xx: the outcome is unknown in general, but the
// SDK reports the bank's last answer as it is, as for any other call.
func TestDelete_retried5xxIsKept(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{deletes: []int{http.StatusBadGateway}}
			cli := f.serve(t, tc.statusPath)

			err := tc.call(context.Background(), cli)
			assertStatusError(t, err, http.StatusBadGateway)
			assert.Equal(t, 0, f.statusCalls)
		})
	}
}

// readBody reads the request body through GetBody, as a body-logging
// hook or doer does.
func readBody(r *http.Request) {
	if r.GetBody != nil {
		if b, err := r.GetBody(); err == nil {
			_, _ = io.Copy(io.Discard, b)
			_ = b.Close()
		}
	}
}

// getBodyDoer reads the body through GetBody before sending, as a
// body-logging doer or one that follows a 307 does.
type getBodyDoer struct{ next *http.Client }

func (d getBodyDoer) Do(r *http.Request) (*http.Response, error) {
	readBody(r)

	return d.next.Do(r)
}

// A 4xx on the only attempt stays the bank's answer whatever else
// touches the request: a caller's hook or doer that calls GetBody does
// not make it a repeated attempt.
func TestDelete_first4xxWithGetBodyReaders(t *testing.T) {
	for _, tc := range deleteCases {
		for name, opt := range map[string]func(*http.Client) monobank.Option{
			"hook": func(*http.Client) monobank.Option { return monobank.WithRequestHook(readBody) },
			"doer": func(hc *http.Client) monobank.Option { return monobank.WithHTTPDoer(getBodyDoer{hc}) },
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				f := &fakeBank{deletes: []int{http.StatusBadRequest}, statusCode: http.StatusOK, statusBody: tc.done}
				cli := f.serve(t, tc.statusPath, opt)

				err := tc.call(context.Background(), cli)
				assertStatusError(t, err, http.StatusBadRequest)
				assert.Equal(t, 1, f.deleteCalls)
				assert.Equal(t, 0, f.statusCalls)
			})
		}
	}
}

// The attempt counter composes with a request hook the caller
// installed: both run, and a retried 4xx is still checked.
func TestDelete_retried4xxWithCallerHook(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			var hookCalls atomic.Int32
			f := &fakeBank{
				deletes:    []int{http.StatusBadGateway, http.StatusBadRequest},
				statusCode: http.StatusOK, statusBody: tc.done,
			}
			cli := f.serve(t, tc.statusPath, func(*http.Client) monobank.Option {
				return monobank.WithRequestHook(func(*http.Request) { hookCalls.Add(1) })
			})

			require.NoError(t, tc.call(context.Background(), cli))
			// Two DELETEs and one status read.
			assert.Equal(t, int32(3), hookCalls.Load(), "the caller's hook still runs on every attempt")
		})
	}
}

// An attempt that could not connect took nothing back, so the 4xx of the next
// one is the bank's answer and the status is not read.
func TestDelete_4xxAfterNoConnectionIsError(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{deletes: []int{http.StatusBadRequest}, statusCode: http.StatusOK, statusBody: tc.done}
			var dials atomic.Int32
			cli := f.serve(t, tc.statusPath, func(*http.Client) monobank.Option {
				return monobank.WithHTTPClient(&http.Client{Transport: &http.Transport{
					DisableKeepAlives: true,
					DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
						if dials.Add(1) == 1 {
							return nil, errors.New("connection refused")
						}

						return (&net.Dialer{}).DialContext(ctx, network, addr)
					},
				}})
			})

			err := tc.call(context.Background(), cli)

			var apiErr *monobank.APIError
			require.ErrorAs(t, err, &apiErr)
			require.NotErrorIs(t, err, ErrOutcomeUnknown)
			assert.Equal(t, 1, f.deleteCalls)
			assert.Zero(t, f.statusCalls)
		})
	}
}

// The rules of 2026-12-30: an attempt refused with 429 changed nothing, so
// nothing is read back; after one that may have been carried out the status
// decides, and a 404 of both means that nothing is left.
func TestDelete_repeatRefused(t *testing.T) {
	for _, tc := range deleteCases {
		for _, r := range []struct {
			name          string
			deletes       []int
			statusCode    int
			statusBody    string
			reads         int
			done, unknown bool
		}{
			{"429, 404", []int{429, 404}, 200, tc.done, 0, false, false},
			{"429, 400", []int{429, 400}, 200, tc.done, 0, false, false},
			{"502, 404, read says done", []int{502, 404}, 200, tc.done, 1, true, false},
			{"502, 404, read says live", []int{502, 404}, 200, tc.live, 1, false, false},
			{"502, 404, read 404", []int{502, 404}, 404, `{}`, 1, true, false},
			{"502, 404, read 403", []int{502, 404}, 403, `{}`, 1, false, true},
			{"502, 404, read 404 with a page", []int{502, 404}, 404, `<html>`, 1, false, true},
			{"502, 409, read 404", []int{502, 409}, 404, `{}`, 1, false, true},
		} {
			t.Run(tc.name+" "+r.name, func(t *testing.T) {
				f := &fakeBank{deletes: r.deletes, statusCode: r.statusCode, statusBody: r.statusBody}
				err := tc.call(t.Context(), f.serve(t, tc.statusPath))
				assert.Equal(t, r.reads, f.statusCalls)
				if r.done {
					require.NoError(t, err)

					return
				}
				assertStatusError(t, err, r.deletes[1])
				assert.Equal(t, r.unknown, errors.Is(err, ErrOutcomeUnknown))
				assert.Equal(t, r.unknown, monobank.MayHaveBeenDone(err))
			})
		}
	}
}
