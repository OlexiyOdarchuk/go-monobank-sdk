package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

const (
	// hookShutdown is the context of a Shutdown in these tests, and
	// hookGuard when a call that has not returned counts as stuck. In real
	// time: synctest does not see a goroutine waiting for a mutex as idle.
	hookShutdown = 50 * time.Millisecond
	hookGuard    = 5 * time.Second
)

// untilCancelled is a target that does not answer before its context ends.
func untilCancelled(ctx context.Context, _ int) outcome {
	<-ctx.Done()

	return outcome{kind: retry, reason: "network error"}
}

// reportSites are the places that call OnError of a relay in use on a
// goroutine Shutdown does not wait for. make returns a relay with hook as its OnError, and
// what causes the report.
var reportSites = []struct {
	name, report string
	make         func(t *testing.T, hook func(error)) (*Relay, func())
}{
	{"a full queue", "is full", func(t *testing.T, hook func(error)) (*Relay, func()) {
		r := newRelay(t, Options{OnError: hook}, &attemptLog{answer: untilCancelled})

		return r, func() {
			for i := range maxInFlight + maxQueued + 1 {
				if r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("tx", i), -1))) != nil {
					return // stopped by the hook
				}
			}
		}
	}},
	{"the owner's accounts", "accounts could not be read", func(t *testing.T, hook func(error)) (*Relay, func()) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { return nil, errors.New("down") }}
		r := newRelay(t, Options{Owner: info, OnError: hook}, &attemptLog{answer: answerWith(ok200)})

		return r, func() { _ = r.Forward(context.Background(), delivery(t, stmt("card", "tx", -1))) }
	}},
	{"the record", "record a queued event", func(t *testing.T, hook func(error)) (*Relay, func()) {
		r := newRelay(t, Options{Record: &fakeRecord{addErr: errors.New("store full")}, OnError: hook},
			&attemptLog{answer: answerWith(ok200)})

		return r, func() { _ = r.Forward(context.Background(), delivery(t, stmt("a", "tx", -1))) }
	}},
	{"the owner's clientId", "clientId could not be read", func(t *testing.T, hook func(error)) (*Relay, func()) {
		return checkSite(t, hook, &ownerReader{err: errors.New("down")}, "", &fakeBank{})
	}},
	{"another clientId", "is not the clientId of Options.Owner", func(t *testing.T, hook func(error)) (*Relay, func()) {
		return checkSite(t, hook, &ownerReader{id: ownerID}, "another", &fakeBank{})
	}},
	{"an account-token check", "could not be reached", func(t *testing.T, hook func(error)) (*Relay, func()) {
		fake := &fakeBank{}
		fake.unreached.Store(true)

		return checkSite(t, hook, nil, ownerID, fake)
	}},
	{"the state file's directory", "could not be synced", func(t *testing.T, hook func(error)) (*Relay, func()) {
		r := writeSite(t, hook, &dirSyncError{err: errState})

		return r, func() { _, _ = r.IssueKey(context.Background(), KeyRequest{}) }
	}},
	{"the state file", errState.Error(), func(t *testing.T, hook func(error)) (*Relay, func()) {
		r := writeSite(t, hook, errState)

		return r, func() { call(t, r.APIHandler(), http.MethodPost, "/relay/v1/keys", adminSecret, `{}`) }
	}},
}

// writeSite is a relay whose writes of the state file end with writeErr.
func writeSite(t *testing.T, hook func(error), writeErr error) *Relay {
	t.Helper()
	r, err := New(Options{AnyAccount: true, OnError: hook, API: &APIOptions{
		IngressURL: "https://relay.example/hook", AdminSecret: NewSecret(adminSecret),
		StateFile: filepath.Join(t.TempDir(), "relay.json"),
	}})
	require.NoError(t, err)
	r.api.write = func(string, []byte) error { return writeErr }

	return r
}

func checkSite(t *testing.T, hook func(error), owner *ownerReader, clientID string, fake *fakeBank) (*Relay, func()) {
	t.Helper()
	opts := Options{AnyAccount: true, OnError: hook, API: &APIOptions{
		IngressURL: "https://relay.example/hook",
		AccountCheck: &AccountCheck{ClientID: clientID, Options: []monobank.Option{
			monobank.WithHTTPClient(&http.Client{Transport: fake}),
		}},
	}}
	if owner != nil {
		opts.Owner = owner
	}
	r, err := New(opts)
	require.NoError(t, err)

	return r, func() { call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "") }
}

func returned(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(hookGuard):
		require.FailNow(t, what+" did not return")
	}
}

// Shutdown does not wait for the goroutine an OnError runs on outside a
// delivery, so an OnError called there may call Shutdown itself.
func TestOnErrorOutsideADeliveryMayCallShutdown(t *testing.T) {
	for _, site := range reportSites {
		t.Run(site.name, func(t *testing.T) {
			var r *Relay
			var once atomic.Bool
			var report error
			r, cause := site.make(t, func(err error) {
				if !once.CompareAndSwap(false, true) {
					return
				}
				report = err
				ctx, cancel := context.WithTimeout(context.Background(), hookShutdown)
				defer cancel()
				_ = r.Shutdown(ctx)
			})
			done := make(chan struct{})
			go func() { defer close(done); cause() }()
			returned(t, done, "the call whose OnError calls Shutdown")
			require.ErrorContains(t, report, site.report)
			assert.True(t, r.Stopping())
		})
	}
}

// An OnError that blocks outside a delivery does not keep Shutdown past
// its context.
func TestShutdownDoesNotWaitForOnErrorOutsideADelivery(t *testing.T) {
	for _, site := range reportSites {
		t.Run(site.name, func(t *testing.T) {
			var once atomic.Bool
			var report error
			entered, release := make(chan struct{}), make(chan struct{})
			letGo := sync.OnceFunc(func() { close(release) })
			t.Cleanup(letGo)
			r, cause := site.make(t, func(err error) {
				if once.CompareAndSwap(false, true) {
					report = err
					close(entered)
					<-release
				}
			})
			caused := make(chan struct{})
			go func() { defer close(caused); cause() }()
			returned(t, entered, "waiting for the report")
			require.ErrorContains(t, report, site.report)

			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				ctx, cancel := context.WithTimeout(context.Background(), hookShutdown)
				defer cancel()
				_ = r.Shutdown(ctx)
			}()
			returned(t, stopped, "Shutdown")
			letGo()
			returned(t, caused, "the call that reported")
		})
	}
}

// An event that overflows several queues is reported once per target, in
// the targets' order, before Forward returns.
func TestFullQueuesAreReportedInTheOrderOfTheTargets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log errs
		r := newRelay(t, Options{OnError: log.add, Targets: []Target{
			{URL: "https://a.example/"}, {URL: "https://b.example/"}, {URL: "https://c.example/"},
		}}, &attemptLog{answer: untilCancelled})
		for i := range maxInFlight + maxQueued {
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("tx", i), -1))))
			synctest.Wait()
		}
		require.Empty(t, log.text())
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "last", -1))))
		assert.Equal(t, "relay: the queue of the target at a.example is full; its oldest delivery was dropped\n"+
			"relay: the queue of the target at b.example is full; its oldest delivery was dropped\n"+
			"relay: the queue of the target at c.example is full; its oldest delivery was dropped\n", log.text())
		shutdownNow(t, r)
	})
}

// New reports a stored target the options no longer allow before it
// returns, so the hook has no Relay to call Shutdown on yet.
func TestNewCallsOnErrorBeforeItReturns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	data, err := json.Marshal(stateFile{Version: stateVersion, Keys: []stateKey{}, Targets: []storedTarget{
		{ID: newTargetID(), URL: "https://a.example/", Owner: ownerAdmin},
	}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	var r *Relay
	var reported []error
	r, err = New(Options{
		AnyAccount: true,
		OnError: func(err error) {
			assert.Nil(t, r, "New has not returned")
			reported = append(reported, err)
		},
		// No AdminSecret: the admin's target is held back.
		API: &APIOptions{IngressURL: "https://relay.example/hook", StateFile: path},
	})
	require.NoError(t, err)
	require.NotNil(t, r)
	require.Len(t, reported, 1)
	assert.Contains(t, reported[0].Error(), "the options no longer allow it")
}

// A target that does not take the event loses nothing to it, though its
// queue is full: it is not among those to report.
func TestOnlyATargetThatTookTheEventIsFull(t *testing.T) {
	for name, refuse := range map[string]func(*Relay, *target){
		"control":  func(*Relay, *target) {},
		"paused":   func(_ *Relay, tg *target) { tg.paused = true },
		"removed":  func(_ *Relay, tg *target) { tg.removed = true },
		"stopping": func(r *Relay, _ *target) { r.stopping.Store(true) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newRelay(t, Options{}, &attemptLog{answer: untilCancelled})
				for i := range maxInFlight + maxQueued {
					require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("tx", i), -1))))
					synctest.Wait()
				}
				tg := r.targets[0]
				tg.mu.Lock()
				refuse(r, tg)
				tg.mu.Unlock()
				full, ok := r.enqueueAll(r.targets, &forward{})
				assert.Equal(t, name != "stopping", ok)
				st := r.Targets()[0]
				assert.Equal(t, maxQueued, st.Queued)
				if name == "control" {
					assert.Equal(t, []*target{tg}, full)
					assert.Equal(t, uint64(1), st.Dropped)
				} else {
					assert.Empty(t, full)
					assert.Zero(t, st.Dropped)
				}
				shutdownNow(t, r)
			})
		})
	}
}

// A ClientID that differs from the owner's is reported without holding
// a lock other tokens' checks need: while the hook runs, another
// account-token check must not wait for it.
func TestAccountCheckMismatchReportDoesNotHoldUpChecks(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(letGo)
	var calls atomic.Int32
	var report error
	r, err := New(Options{
		AnyAccount: true,
		Owner:      &ownerReader{id: ownerID},
		OnError: func(err error) {
			if calls.Add(1) == 1 {
				report = err
				close(entered)
				<-release
			}
		},
		API: &APIOptions{
			IngressURL: "https://relay.example/hook",
			AccountCheck: &AccountCheck{ClientID: "another", Options: []monobank.Option{
				monobank.WithHTTPClient(&http.Client{Transport: &fakeBank{}}),
			}},
		},
	})
	require.NoError(t, err)
	h := r.APIHandler()
	first := make(chan struct{})
	go func() {
		defer close(first)
		_ = call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "")
	}()
	returned(t, entered, "waiting for the OnError call")
	require.EqualError(t, report, "relay: AccountCheck.ClientID is not the clientId of Options.Owner; account tokens are refused")

	second := make(chan int, 1)
	go func() {
		second <- call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "").Code
	}()
	select {
	case code := <-second:
		assert.Equal(t, http.StatusServiceUnavailable, code)
	case <-time.After(hookGuard):
		letGo()
		<-first
		<-second
		t.Fatal("another account-token check waited for the OnError hook")
	}
	letGo()
	returned(t, first, "the check whose OnError blocked")
	assert.Equal(t, int32(1), calls.Load(), "the mismatch is reported once")
}

// A slow OnError for the owner's accounts does not hold the owner's
// semaphore: another delivery that needs the list gets its answer
// without waiting for the hook.
func TestSlowOnErrorForOwnersAccountsDoesNotHoldTheLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		letGo := sync.OnceFunc(func() { close(release) })
		defer letGo()
		var once atomic.Bool
		var report error
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
			return nil, errors.New("down")
		}}
		r := newRelay(t, Options{Owner: info, OnError: func(err error) {
			if once.CompareAndSwap(false, true) {
				report = err
				close(entered)
				<-release
			}
		}}, &attemptLog{answer: answerWith(ok200)})
		first := make(chan struct{})
		go func() {
			defer close(first)
			assert.NoError(t, r.Forward(context.Background(), delivery(t, stmt("card", "1", -1))))
		}()
		<-entered
		require.EqualError(t, report, "relay: the owner's accounts could not be read from client-info; "+
			"events of accounts not known yet are not relayed until a later read: down")

		start := time.Now()
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("card", "2", -1))))
		elapsed := time.Since(start)
		letGo()
		<-first
		assert.Less(t, elapsed, accountsWait, "the second delivery waited for the OnError hook")
		assert.Equal(t, int32(1), info.reads.Load(), "the recent attempt is reused")
	})
}

// A slow OnError for the owner's clientId does not hold the owner's
// semaphore: another account-token check is answered without waiting
// for the hook.
func TestSlowOnErrorForOwnersClientIDDoesNotHoldTheLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		letGo := sync.OnceFunc(func() { close(release) })
		defer letGo()
		var once atomic.Bool
		var report error
		r, err := New(Options{
			Owner: &ownerReader{err: errors.New("down")},
			OnError: func(err error) {
				if once.CompareAndSwap(false, true) {
					report = err
					close(entered)
					<-release
				}
			},
			API: &APIOptions{
				IngressURL: "https://relay.example/hook",
				AccountCheck: &AccountCheck{Options: []monobank.Option{
					monobank.WithHTTPClient(&http.Client{Transport: &fakeBank{}}),
				}},
			},
		})
		require.NoError(t, err)
		h := r.APIHandler()
		first := make(chan struct{})
		go func() {
			defer close(first)
			_ = call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "")
		}()
		<-entered
		require.EqualError(t, report, "relay: the owner's clientId could not be read from client-info; "+
			"account tokens cannot be checked until a later read")

		start := time.Now()
		rec := call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "")
		elapsed := time.Since(start)
		letGo()
		<-first
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Less(t, elapsed, bankCheckTimeout, "the second check waited for the OnError hook")
	})
}
