package openbanking

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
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

func (f *fakeBank) serve(t *testing.T, statusPath string) *Client {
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
	cli := New(
		monobank.WithBaseURL(srv.URL),
		monobank.WithHTTPClient(srv.Client()),
		monobank.WithRetry(2, time.Millisecond, time.Millisecond),
	)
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
