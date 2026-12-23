package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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

// reportSites are the places that call OnError on a goroutine Shutdown
// does not wait for. make returns a relay with hook as its OnError, and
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
		r, err := New(Options{AnyAccount: true, OnError: hook, API: &APIOptions{
			IngressURL: "https://relay.example/hook", StateFile: filepath.Join(t.TempDir(), "relay.json"),
		}})
		require.NoError(t, err)
		r.api.write = func(string, []byte) error { return &dirSyncError{err: errState} }

		return r, func() { _, _ = r.IssueKey(context.Background(), KeyRequest{}) }
	}},
	{"the state file", errState.Error(), func(t *testing.T, hook func(error)) (*Relay, func()) {
		r, err := New(Options{AnyAccount: true, OnError: hook, API: &APIOptions{
			IngressURL: "https://relay.example/hook", StateFile: filepath.Join(t.TempDir(), "relay.json"),
		}})
		require.NoError(t, err)

		return r, func() { _ = r.keyError(errState) }
	}},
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
