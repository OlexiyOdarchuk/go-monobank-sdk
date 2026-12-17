package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// testAccountID is data.account of testWebhookBody, a jar.
const testAccountID = "GdIXP9tJybhRwW4yl457iw"

// otherAccountID is an account the test events are not on.
const otherAccountID = "other"

type ctxKey struct{}

func TestNewHandler_invalidAccounts(t *testing.T) {
	onEvent := func(context.Context, *Response) error { return nil }
	keys := &fakeKeyProvider{key: &bank.ServerKey{}}
	for name, ids := range map[string][]string{
		"empty list": {},
		"empty id":   {"acc", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewHandler(context.Background(), Options{Keys: keys, OnEvent: onEvent, Accounts: ids})
			assert.ErrorIs(t, err, ErrInvalidAccounts)
		})
	}
}

func TestHandler_Accounts(t *testing.T) {
	type result struct {
		events, others int
		claims         int
	}
	run := func(t *testing.T, accounts []string, other bool) (result, int) {
		t.Helper()
		var res result
		store := newSharedClaims()
		opts := Options{
			Accounts:   accounts,
			DedupClaim: countingClaims{store, &res.claims},
			OnEvent: func(context.Context, *Response) error {
				res.events++

				return nil
			},
		}
		if other {
			opts.OnOtherAccount = func(_ context.Context, e *Response) {
				assert.Equal(t, testAccountID, e.Data.AccountID)
				res.others++
			}
		}
		h, _ := newTestHandler(t, opts)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, validPOST())

		return res, w.Code
	}

	t.Run("listed account reaches OnEvent", func(t *testing.T) {
		res, code := run(t, []string{otherAccountID, testAccountID}, true)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, result{events: 1, claims: 1}, res)
	})
	t.Run("other account is acked without the deduper", func(t *testing.T) {
		res, code := run(t, []string{otherAccountID}, true)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, result{others: 1}, res)
	})
	t.Run("other account without OnOtherAccount", func(t *testing.T) {
		res, code := run(t, []string{otherAccountID}, false)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, result{}, res)
	})
	t.Run("nil list delivers everything", func(t *testing.T) {
		res, code := run(t, nil, true)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, result{events: 1, claims: 1}, res)
	})
	t.Run("the list is copied", func(t *testing.T) {
		ids := []string{testAccountID}
		var events int
		h, _ := newTestHandler(t, Options{
			Accounts: ids,
			OnEvent: func(context.Context, *Response) error {
				events++

				return nil
			},
		})
		ids[0] = otherAccountID
		h.ServeHTTP(httptest.NewRecorder(), validPOST())
		assert.Equal(t, 1, events)
	})
}

// countingClaims counts Claim calls.
type countingClaims struct {
	*sharedClaims
	n *int
}

func (c countingClaims) Claim(ctx context.Context, id string) (ClaimState, error) {
	*c.n++

	return c.sharedClaims.Claim(ctx, id)
}

// OnEvent must finish and be recorded when the request ends while it
// runs, with every kind of deduper, and keep the request's values.
func TestHandler_OnEventOutlivesRequest(t *testing.T) {
	legacy := NewMemoryDeduper(8)
	withCtx := newCtxDeduper()
	claims := newSharedClaims()
	cases := []struct {
		name     string
		opts     Options
		recorded func() bool
	}{
		{"no deduper", Options{}, nil},
		{"Dedup", Options{Dedup: legacy}, func() bool { return legacy.Has(testTxID) }},
		{"DedupContext", Options{DedupContext: withCtx}, func() bool { return withCtx.mem.Has(testTxID) }},
		{"DedupClaim", Options{DedupClaim: claims}, func() bool {
			claims.mu.Lock()
			defer claims.mu.Unlock()

			return claims.state[testTxID] == ClaimDone
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var ctxErr atomic.Value
			opts := tc.opts
			opts.OnEvent = func(ctx context.Context, _ *Response) error {
				close(entered)
				<-release
				ctxErr.Store(errOrNil{ctx.Err()})
				assert.Equal(t, "v", ctx.Value(ctxKey{}))
				_, ok := ctx.Deadline()
				assert.True(t, ok, "bounded by EventTimeout")

				return nil
			}
			h, _ := newTestHandler(t, opts)
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "v"))
			done := serveAsync(h, validPOST().WithContext(ctx))
			recv(t, entered)
			cancel()
			close(release)

			assert.Equal(t, http.StatusOK, recv(t, done))
			assert.Equal(t, errOrNil{}, ctxErr.Load())
			if tc.recorded != nil {
				assert.True(t, tc.recorded(), "recorded by the deduper")
			}
		})
	}
}

// errOrNil lets atomic.Value hold a nil error.
type errOrNil struct{ err error }

// testTxID is statementItem.id of testWebhookBody.
const testTxID = "XfHmJ0KH0p1jVAw58w"

// The first delivery's request ending must not let a waiting duplicate
// in before its OnEvent has finished.
func TestHandler_duplicateWaitsForDetachedOnEvent(t *testing.T) {
	d := newDupHarness(t, func() error { return nil })
	ctxA, cancelA := context.WithCancel(context.Background())
	doneA := d.serve(validPOST().WithContext(ctxA))
	recv(t, d.entered)
	doneB := d.serve(validPOST())
	recv(t, d.waiting)
	cancelA()
	select {
	case code := <-doneB:
		t.Fatalf("duplicate answered %d while the first OnEvent ran", code)
	case <-time.After(50 * time.Millisecond):
	}
	close(d.release)

	assert.Equal(t, http.StatusOK, recv(t, doneA))
	assert.Equal(t, http.StatusOK, recv(t, doneB))
	assert.Equal(t, int32(1), d.count.Load())
}

func TestHandler_EventTimeout(t *testing.T) {
	t.Run("ends OnEvent's context and releases the claim", func(t *testing.T) {
		store := newSharedClaims()
		var log errLog
		h, _ := newTestHandler(t, Options{
			DedupClaim:   store,
			EventTimeout: 20 * time.Millisecond,
			OnError:      log.add,
			OnEvent: func(ctx context.Context, _ *Response) error {
				<-ctx.Done()

				return ctx.Err()
			},
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, validPOST())

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		require.Len(t, log.all(), 1)
		assert.ErrorIs(t, log.all()[0], context.DeadlineExceeded)
		assert.Equal(t, 1, store.releases)
		assert.Equal(t, []error{nil}, store.ctxErrs, "Release gets its own bound")
		assert.Empty(t, store.state)
	})
	t.Run("defaults to 30 s", func(t *testing.T) {
		var left time.Duration
		h, _ := newTestHandler(t, Options{OnEvent: func(ctx context.Context, _ *Response) error {
			dl, _ := ctx.Deadline()
			left = time.Until(dl)

			return nil
		}})
		h.ServeHTTP(httptest.NewRecorder(), validPOST())
		assert.InDelta(t, defaultEventTimeout.Seconds(), left.Seconds(), 1)
	})
}

// Over a real connection: the client hangs up mid-OnEvent, the server
// sees its request end, OnEvent still finishes and is recorded, and
// http.Server.Shutdown waits for it.
func TestHandler_hangUpOverNetHTTP(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	reqCtx := make(chan context.Context, 1)
	served := make(chan struct{})
	dedup := NewMemoryDeduper(8)
	h, _ := newTestHandler(t, Options{
		Dedup: dedup,
		OnEvent: func(ctx context.Context, _ *Response) error {
			close(entered)
			<-release

			return ctx.Err()
		},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCtx <- r.Context()
		h.ServeHTTP(w, r)
		close(served)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(testWebhookBody))
	require.NoError(t, err)
	req.Header.Set("X-Sign", testWebhookSign)
	req.Header.Set("X-Key-Id", testServerKeyID)
	clientErr := make(chan error, 1)
	go func() {
		resp, err := srv.Client().Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		clientErr <- err
	}()
	recv(t, entered)
	cancel()
	assert.True(t, errors.Is(recv(t, clientErr), context.Canceled))
	rc := recv(t, reqCtx)
	select {
	case <-rc.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not see the client hang up")
	}

	shut := make(chan error, 1)
	go func() { shut <- srv.Config.Shutdown(context.Background()) }()
	select {
	case <-shut:
		t.Fatal("Shutdown returned while OnEvent was running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	recv(t, served)
	assert.NoError(t, recv(t, shut))
	assert.True(t, dedup.Has(testTxID), "recorded after the hang-up")
}
