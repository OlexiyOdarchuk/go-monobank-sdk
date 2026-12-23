package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

const (
	reportPage = "relay: the bank could not check an account token: HTTP 403 with a page, not an answer of its API"
	report429  = "relay: the bank could not check an account token: HTTP 429"
	report500  = "relay: the bank could not check an account token: HTTP 500"
)

// heldBank is a fake bank that answers a call once release is closed, or
// fails it when the call's own context ends.
func heldBank() (fake *fakeBank, release chan struct{}) {
	release = make(chan struct{})

	return &fakeBank{hold: func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}, release
}

// pending is an account-token request in progress.
type pending struct {
	rec *httptest.ResponseRecorder
	// leave ends the request's context, as net/http does when the client
	// closes the connection.
	leave context.CancelFunc
	done  chan struct{}
}

func (p *pending) returned() bool {
	synctest.Wait()
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// begin starts a request and returns once it waits for something.
func begin(r *Relay, method, path, token string) *pending {
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, method, path, http.NoBody)
	req.Header.Set("X-Token", token)
	p := &pending{rec: httptest.NewRecorder(), leave: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer cancel()
		r.APIHandler().ServeHTTP(p.rec, req)
	}()
	synctest.Wait()

	return p
}

// The bank's answer counts, and is reported, the same whether or not the
// client that asked for the check is still there.
func TestCheckKeepsTheAnswerOfADepartedClient(t *testing.T) {
	status := func(s int32, retryAfter string) func(*fakeBank) {
		return func(b *fakeBank) { b.down.Store(s); b.retryAfter = retryAfter }
	}
	for _, tt := range []struct {
		name  string
		token string
		set   func(*fakeBank)
		// The same token is checked again this long after the answer.
		after      time.Duration
		status     int
		retryAfter string
		// other is the answer about another token then: 503 only when
		// every token is held back.
		other   int
		reports []string
	}{
		{"accepted", ownerToken, func(*fakeBank) {}, 30 * time.Second, http.StatusOK, "", http.StatusForbidden, nil},
		{"another account", otherToken, func(*fakeBank) {}, 30 * time.Second, http.StatusForbidden, "", http.StatusForbidden, nil},
		{"401", ownerToken, status(401, ""), 30 * time.Second, http.StatusForbidden, "", http.StatusForbidden, nil},
		{"403", ownerToken, status(403, ""), 30 * time.Second, http.StatusForbidden, "", http.StatusForbidden, nil},
		{"403 with a page", ownerToken, func(b *fakeBank) {
			b.page.Store(&bankPage{http.StatusForbidden, "text/html", blockPage})
			b.retryAfter = "60"
		}, 30 * time.Second, http.StatusServiceUnavailable, "30", http.StatusServiceUnavailable, []string{reportPage}},
		{"429", ownerToken, status(429, "60"), 30 * time.Second, http.StatusServiceUnavailable, "30", http.StatusForbidden, []string{report429}},
		{"429 for longer than the maximum", ownerToken, status(429, "3600"), 30 * time.Second,
			http.StatusServiceUnavailable, "270", http.StatusForbidden, []string{report429}},
		{"500", ownerToken, status(500, "60"), 30 * time.Second, http.StatusServiceUnavailable, "30", http.StatusForbidden, []string{report500}},
		{"500 without Retry-After", ownerToken, status(500, ""), 2 * time.Second,
			http.StatusServiceUnavailable, "3", http.StatusServiceUnavailable, []string{report500}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake, release := heldBank()
				tt.set(fake)
				var errs []error
				r := accountRelay(t, fake, &errs)
				p := begin(r, http.MethodGet, "/relay/v1/whoami", tt.token)
				require.Equal(t, int32(1), fake.calls.Load())
				p.leave()
				synctest.Wait()
				time.Sleep(time.Second)
				close(release)
				<-p.done
				var got []string
				for _, err := range errs {
					got = append(got, err.Error())
				}
				assert.Equal(t, tt.reports, got)

				time.Sleep(tt.after)
				rec := checkToken(r, tt.token)
				assert.Equal(t, tt.status, rec.Code)
				assert.Equal(t, tt.retryAfter, rec.Header().Get("Retry-After"))
				assert.Equal(t, int32(1), fake.calls.Load(), "the kept answer needs no call")
				if tt.after >= bankCheckInterval {
					// Not remembered, so asked about unless all are held back.
					fake.down.Store(0)
					assert.Equal(t, tt.other, checkToken(r, "a-third-token").Code)
					calls := int32(2)
					if tt.other == http.StatusServiceUnavailable {
						calls = 1
					}
					assert.Equal(t, calls, fake.calls.Load(), "calls after a check of another token")
				}
			})
		})
	}
}

// A call the bank does not answer ends at its own timeout, whether or not
// the client is still there.
func TestCheckOfADepartedClientIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake, _ := heldBank()
		var errs []error
		r := accountRelay(t, fake, &errs)
		start := time.Now()
		p := begin(r, http.MethodGet, "/relay/v1/whoami", ownerToken)
		p.leave()
		select {
		case <-p.done:
		case <-time.After(time.Hour):
			require.FailNow(t, "the call has no timeout")
		}
		assert.Equal(t, bankCheckTimeout, time.Since(start))
		require.Len(t, errs, 1)
		require.EqualError(t, errs[0], reportUnreached)

		time.Sleep(2 * time.Second)
		rec := checkToken(r, ownerToken)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "3", rec.Header().Get("Retry-After"))
		assert.Equal(t, int32(1), fake.calls.Load())
		assert.Zero(t, r.api.check.locks.Len(), "the token's lock is free")
	})
}

// A client that waits for another check of the same token stops waiting
// when it goes away: nothing is asked, kept or reported for it.
func TestDepartedClientStopsWaitingForTheTokensLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake, release := heldBank()
		var errs []error
		r := accountRelay(t, fake, &errs)
		first := begin(r, http.MethodGet, "/relay/v1/whoami", ownerToken)
		second := begin(r, http.MethodGet, "/relay/v1/whoami", ownerToken)
		second.leave()
		assert.True(t, second.returned(), "it does not wait for the first check")
		assert.False(t, first.returned())
		assert.Empty(t, r.api.check.cache)
		close(release)
		<-first.done
		<-second.done
		assert.Equal(t, http.StatusOK, first.rec.Code)
		assert.Equal(t, int32(1), fake.calls.Load())
		assert.Empty(t, errs)
	})
}

// A check that waits for one whose client went away gets its answer.
func TestConcurrentCheckUsesTheAnswerOfADepartedClient(t *testing.T) {
	for _, tt := range []struct {
		name       string
		down       int32
		status     int
		retryAfter string
	}{
		{"accepted", 0, http.StatusOK, ""},
		{"429", http.StatusTooManyRequests, http.StatusServiceUnavailable, "60"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake, release := heldBank()
				fake.down.Store(tt.down)
				fake.retryAfter = "60"
				r := accountRelay(t, fake, nil)
				first := begin(r, http.MethodGet, "/relay/v1/whoami", ownerToken)
				second := begin(r, http.MethodGet, "/relay/v1/whoami", ownerToken)
				first.leave()
				synctest.Wait()
				close(release)
				<-first.done
				<-second.done
				assert.Equal(t, tt.status, second.rec.Code)
				assert.Equal(t, tt.retryAfter, second.rec.Header().Get("Retry-After"))
				assert.Equal(t, int32(1), fake.calls.Load())
			})
		})
	}
}

// Only a token the bank refused counts as a failed credential, whether or
// not the client that sent it is still there.
func TestFailedCredentialOfADepartedClient(t *testing.T) {
	for _, tt := range []struct {
		name     string
		token    string
		down     int32
		status   int
		failures int
	}{
		{"accepted", ownerToken, 0, http.StatusServiceUnavailable, 0},
		{"another account", otherToken, 0, http.StatusForbidden, 1},
		{"401", ownerToken, http.StatusUnauthorized, http.StatusForbidden, 1},
		{"403", ownerToken, http.StatusForbidden, http.StatusForbidden, 1},
		{"429", ownerToken, http.StatusTooManyRequests, http.StatusServiceUnavailable, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake, release := heldBank()
				fake.down.Store(tt.down)
				r := accountRelay(t, fake, nil)
				p := begin(r, http.MethodGet, "/relay/v1/whoami", tt.token)
				p.leave()
				synctest.Wait()
				close(release)
				<-p.done
				assert.Equal(t, tt.status, p.rec.Code)
				assert.Len(t, failureTimes(r.api, "192.0.2.1"), tt.failures)
			})
		})
	}
}

// heldOwnerRelay is a relay that reads the owner's clientId before it asks
// fake about a token; the read ends once read is closed.
func heldOwnerRelay(t *testing.T, fake *fakeBank, hook func(error)) (r *Relay, read chan struct{}) {
	t.Helper()
	read = make(chan struct{})
	info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
		<-read

		return &bank.ClientInfo{ID: ownerID}, nil
	}}

	return newRelay(t, Options{Owner: info, OnError: hook, API: &APIOptions{
		IngressURL: "https://relay.example/hook",
		AccountCheck: &AccountCheck{Options: []monobank.Option{
			monobank.WithHTTPClient(&http.Client{Transport: fake}),
		}},
	}}, &attemptLog{answer: answerWith(ok200)}), read
}

// The answer to a client gone before the call is 503 with the time left of
// a pause that runs by then, and no failed credential.
func TestDepartedClientBeforeTheCallGetsThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBank{}
		r, read := heldOwnerRelay(t, fake, nil)
		p := begin(r, http.MethodGet, "/relay/v1/whoami", ownerToken)
		p.leave()
		r.api.check.pause(time.Minute, time.Now())
		close(read)
		<-p.done
		assert.Equal(t, http.StatusServiceUnavailable, p.rec.Code)
		assert.Equal(t, "60", p.rec.Header().Get("Retry-After"))
		assert.Empty(t, failureTimes(r.api, "192.0.2.1"))
		assert.Zero(t, fake.calls.Load())
	})
}

// A client gone before the bank is asked starts no call: the next check of
// the token need not wait.
func TestDepartedClientStartsNoBankCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBank{}
		var log errs
		r, read := heldOwnerRelay(t, fake, log.add)
		p := begin(r, http.MethodGet, "/relay/v1/whoami", ownerToken)
		p.leave()
		close(read)
		<-p.done
		assert.Zero(t, fake.calls.Load())
		assert.Empty(t, log.text())
		assert.Equal(t, http.StatusOK, checkToken(r, ownerToken).Code)
	})
}

// The answer is kept, but the request of a client that went away during
// the call goes no further.
func TestRequestOfADepartedClientIsNotServed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake, release := heldBank()
		r := accountRelay(t, fake, nil)
		p := begin(r, http.MethodPost, "/relay/v1/keys", ownerToken)
		p.leave()
		synctest.Wait()
		close(release)
		<-p.done
		assert.Equal(t, http.StatusServiceUnavailable, p.rec.Code)
		assert.Equal(t, "5", p.rec.Header().Get("Retry-After"))
		assert.Equal(t, http.StatusOK, checkToken(r, ownerToken).Code)
		assert.Equal(t, int32(1), fake.calls.Load())
	})
}

// Shutdown does not wait for a check in progress, and the answer that
// comes after it is not kept.
func TestShutdownDuringTheCheckOfADepartedClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake, release := heldBank()
		r := accountRelay(t, fake, nil)
		p := begin(r, http.MethodGet, pathClientInfo, ownerToken)
		p.leave()
		start := time.Now()
		require.NoError(t, r.Shutdown(context.Background()))
		assert.Zero(t, time.Since(start))
		assert.False(t, p.returned())
		close(release)
		<-p.done
		assert.Nil(t, r.api.check.cache)
		r.api.check.timers.Wait() // no timer was started
		assert.Zero(t, time.Since(start))
		assert.Zero(t, r.api.check.locks.Len())
	})
}
