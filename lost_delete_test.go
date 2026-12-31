package monobank_test

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/h2test"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/refusedtest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

// The deletes whose 404 on a repeat the SDK reads are repeated also after a
// request that got no answer (#587, decision of 2026-12-31): that attempt may
// have been carried out.
func TestDeletes_repeatedAfterALostAnswer(t *testing.T) {
	t.Parallel()
	const (
		id   = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
		lost = 0  // the server got the request and dropped the connection
		hang = -1 // it answers later than the attempt may last
		cut  = -2 // it answered with the expected status and dropped the connection
	)
	type method struct {
		call     func(context.Context, ...monobank.Option) error
		status   int
		batch    bool // a 404 of the repeat does not say which are gone
		openBank bool // it reads the state after a refusal of the repeat
	}
	for name, m := range map[string]method{
		"DeleteContact": {status: 200, call: func(ctx context.Context, o ...monobank.Option) error {
			return business.New("tok", o...).DeleteContact(ctx, id)
		}},
		"DeleteContactsBatch": {status: 200, batch: true, call: func(ctx context.Context, o ...monobank.Option) error {
			return business.New("tok", o...).DeleteContactsBatch(ctx, []string{id})
		}},
		"DeletePayslips": {status: 204, call: func(ctx context.Context, o ...monobank.Option) error {
			return business.New("tok", o...).DeletePayslips(ctx, &business.DeletePayslipsRequest{Period: "2026-01", Identifications: []string{"1"}})
		}},
		"DeleteImport": {status: 204, call: func(ctx context.Context, o ...monobank.Option) error {
			return business.New("tok", o...).DeleteImport(ctx, "2026-01")
		}},
		"RevokeConsent": {status: 204, openBank: true, call: func(ctx context.Context, o ...monobank.Option) error {
			return openbanking.New(o...).RevokeConsent(ctx, id)
		}},
		"CancelPayment": {status: 204, openBank: true, call: func(ctx context.Context, o ...monobank.Option) error {
			return openbanking.New(o...).CancelPayment(ctx, openbanking.CreditTransfers, id)
		}},
	} {
		for why, tc := range map[string]struct {
			answers []int
			deletes int
			done    bool
			unknown bool
		}{
			"lost, then done":             {[]int{lost, m.status}, 2, true, false},
			"timeout, then done":          {[]int{hang, m.status}, 2, true, false},
			"lost, then 404":              {[]int{lost, 404}, 2, !m.batch, m.batch},
			"lost, 429, then 404":         {[]int{lost, 429, 404}, 3, !m.batch, m.batch},
			"lost, then another 4xx":      {[]int{lost, 403}, 2, false, true},
			"always lost":                 {[]int{lost}, 3, false, false},
			"404 at once":                 {[]int{404}, 1, false, false},
			"an answer that breaks off":   {[]int{cut}, 1, m.status == 204, false}, // a 204 has no body
			"such a one after a lost one": {[]int{lost, cut}, 2, m.status == 204, false},
		} {
			t.Run(name+"/"+why, func(t *testing.T) {
				t.Parallel()             // most of the time is the timeouts
				var deletes atomic.Int32 // a handler can outlive its dropped connection
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					if r.Method != http.MethodDelete { // the state, which nobody knows
						status := http.StatusNotFound
						if slices.Contains(tc.answers, 403) {
							status = http.StatusForbidden
						}
						w.WriteHeader(status)

						return
					}
					switch a := tc.answers[min(int(deletes.Add(1)), len(tc.answers))-1]; a {
					case lost:
						panic(http.ErrAbortHandler)
					case hang:
						<-r.Context().Done()
					case cut:
						w.WriteHeader(m.status)
						if m.status == http.StatusOK {
							_, _ = io.WriteString(w, "{")
						}
						_ = http.NewResponseController(w).Flush()
						panic(http.ErrAbortHandler)
					default:
						w.WriteHeader(a)
					}
				}))
				h := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
				if tc.answers[0] == hang {
					h.Timeout = 500 * time.Millisecond
				}
				err := m.call(t.Context(), monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(h), monobank.WithRetry(3, 1, 1))
				h.CloseIdleConnections()
				srv.Close()
				assert.EqualValues(t, tc.deletes, deletes.Load())
				assert.False(t, monobank.NotSent(err))
				if tc.done {
					require.NoError(t, err)

					return
				}
				require.Error(t, err)
				unknown := business.ErrOutcomeUnknown
				if m.openBank {
					unknown = openbanking.ErrOutcomeUnknown
				}
				if tc.unknown {
					assert.ErrorIs(t, err, unknown)
					assert.True(t, monobank.MayHaveBeenDone(err))
				} else {
					assert.NotErrorIs(t, err, unknown)
				}
			})
		}
	}
}

// A delete is repeated only by the SDK's own retries, and every attempt is
// counted.
func TestDeletes_everyAttemptIsCounted(t *testing.T) {
	const id = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	faults := maps.Clone(h2test.Faults)
	faults["closed"] = h2test.CloseAfterRequest
	for fault, f := range faults {
		for name, call := range map[string]func(...monobank.Option) error{
			"DeleteContact": func(o ...monobank.Option) error { return business.New("tok", o...).DeleteContact(t.Context(), id) },
			"DeleteContactsBatch": func(o ...monobank.Option) error {
				return business.New("tok", o...).DeleteContactsBatch(t.Context(), []string{id})
			},
		} {
			t.Run(fault+"/"+name, func(t *testing.T) {
				for attempts, want := range map[int]int{1: 1, 3: 2} {
					srv := h2test.New(t, f)
					began := 0
					err := call(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client(t)), monobank.WithRetry(attempts, 1, 1),
						monobank.WithRequestHook(func(*http.Request) { began++ }))
					if attempts == 1 {
						require.Error(t, err)
						assert.False(t, monobank.NotSent(err))
					} else {
						require.NoError(t, err)
					}
					assert.Len(t, srv.Requests(), want)
					assert.Equal(t, want, began, "attempts of the client")
				}
			})
		}
	}
}

// The same on a connection that was in use before.
func TestDeletes_repeatedOnAUsedConnection(t *testing.T) {
	const id = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	for name, header := range map[string]http.Header{
		"no key":                  nil,
		"a key":                   {"Idempotency-Key": {"k1"}},
		"empty Idempotency-Key":   {"Idempotency-Key": {""}},
		"empty X-Idempotency-Key": {"X-Idempotency-Key": {""}},
	} {
		for maxAttempts, want := range map[int]int{1: 2, 3: 3} {
			t.Run(fmt.Sprintf("%s/%d", name, maxAttempts), func(t *testing.T) {
				var deletes atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					if deletes.Add(1) == 2 {
						panic(http.ErrAbortHandler)
					}
				}))
				defer srv.Close()
				attempts := 0
				c := business.New("tok", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
					monobank.WithRetry(maxAttempts, 1, 1), monobank.WithRequestHook(func(r *http.Request) {
						attempts++
						maps.Copy(r.Header, header)
					}))
				require.NoError(t, c.DeleteContact(t.Context(), id))

				err := c.DeleteContact(t.Context(), id)

				if maxAttempts == 1 {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				assert.EqualValues(t, want, deletes.Load())
				assert.Equal(t, want, attempts)
			})
		}
	}
}

// A repeat that did not connect leaves open what the attempt before it did.
func TestDeletes_refusedConnectionAfterA502(t *testing.T) {
	const id = "3f1b2c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	for name, call := range map[string]func(...monobank.Option) error{
		"business.DeleteContact":    func(o ...monobank.Option) error { return business.New("tok", o...).DeleteContact(t.Context(), id) },
		"openbanking.RevokeConsent": func(o ...monobank.Option) error { return openbanking.New(o...).RevokeConsent(t.Context(), id) },
	} {
		var answered atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			answered.Add(1)
			w.WriteHeader(http.StatusBadGateway)
		}))
		err := call(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(refusedtest.After(1)), monobank.WithRetry(3, 1, 1))
		srv.Close()
		require.ErrorIs(t, err, syscall.ECONNREFUSED, name)
		assert.EqualValues(t, 1, answered.Load(), name)
		assert.False(t, monobank.NotSent(err), name)
		said := 0
		for _, note := range notes {
			said += strings.Count(err.Error(), note)
		}
		assert.Equal(t, 1, said, "%s: %v", name, err)
		assert.True(t, monobank.MayHaveBeenDone(err), name)
	}
}

// A DELETE of the caller's own is not: what a 404 on its repeat means is not
// known.
func TestDelete_ofTheCallerIsNotRepeatedAfterALostAnswer(t *testing.T) {
	sent := 0
	c := monobank.New(monobank.WithRetry(3, 1, 1), monobank.WithHTTPDoer(doFunc(func(*http.Request) (*http.Response, error) {
		sent++

		return nil, io.ErrUnexpectedEOF
	})))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "/x", http.NoBody)
	require.NoError(t, err)
	require.ErrorIs(t, c.Do(req, nil), io.ErrUnexpectedEOF)
	assert.Equal(t, 1, sent)
}
