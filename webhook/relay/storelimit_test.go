package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

const slow = 1900 * time.Millisecond

// slowStores is a handler's deduper and a relay's Record, each call of which
// takes a time. calls has their names with the time each one was given.
type slowStores struct {
	mu          sync.Mutex
	takes       time.Duration
	ignoreCtx   bool
	recordError error
	done        map[string]bool
	recorded    map[string]bool
	calls       []string
}

func newSlowStores(takes time.Duration) *slowStores {
	return &slowStores{takes: takes, done: map[string]bool{}, recorded: map[string]bool{}}
}

func (s *slowStores) call(ctx context.Context, name string) error {
	limit := "none"
	if end, ok := ctx.Deadline(); ok {
		limit = time.Until(end).String()
	}
	s.mu.Lock()
	s.calls = append(s.calls, name+" "+limit)
	takes := s.takes
	s.mu.Unlock()
	if s.ignoreCtx {
		time.Sleep(takes)

		return nil
	}
	select {
	case <-time.After(takes):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// took returns the calls since the last took.
func (s *slowStores) took() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := s.calls
	s.calls = nil

	return calls
}

type slowDeduper struct{ *slowStores }

func (s slowDeduper) Claim(ctx context.Context, id string) (webhook.ClaimState, error) {
	if err := s.call(ctx, "Claim"); err != nil {
		return 0, err
	}
	if s.done[id] {
		return webhook.ClaimDone, nil
	}

	return webhook.ClaimAcquired, nil
}

func (s slowDeduper) Complete(ctx context.Context, id string) error {
	if err := s.call(ctx, "Complete"); err != nil {
		return err
	}
	s.done[id] = true

	return nil
}

func (s slowDeduper) Release(ctx context.Context, _ string) error { return s.call(ctx, "Release") }

type slowRecordStore struct{ *slowStores }

func (s slowRecordStore) Has(ctx context.Context, key string) (bool, error) {
	if s.recordError != nil {
		return false, s.recordError
	}

	return s.recorded[key], s.call(ctx, "Has")
}

func (s slowRecordStore) Add(ctx context.Context, key string) error {
	if err := s.call(ctx, "Add"); err != nil {
		return err
	}
	s.recorded[key] = true

	return nil
}

// storeRun is a hopsRun whose stores are slow. ranAfter is when the
// application's function ran, since the delivery came.
type storeRun struct {
	*hopsRun
	stores   *slowStores
	reported errs
	came     time.Time
	ranAfter time.Duration
}

func newStoreRun(t *testing.T, stores *slowStores, opts Options, change func(*webhook.Options)) *storeRun {
	t.Helper()
	run := &storeRun{stores: stores}
	opts.Record = slowRecordStore{stores}
	opts.OnError = run.reported.add
	run.hopsRun = newHopsRun(t, opts, func(o *webhook.Options) {
		o.DedupClaim = slowDeduper{stores}
		o.OnError = run.reported.add
		onEvent := o.OnEvent
		o.OnEvent = func(ctx context.Context, e *webhook.Response) error {
			run.ranAfter = time.Since(run.came)

			return onEvent(ctx, e)
		}
		if change != nil {
			change(o)
		}
	})
	t.Cleanup(func() { shutdownNow(t, run.r) })

	return run
}

// deliver returns the answer to a delivery and the time it took.
func (run *storeRun) deliver(body, hops string) string {
	run.t.Helper()
	run.came = time.Now()
	status := run.send(run.h, body, hops)
	took := time.Since(run.came)
	synctest.Wait()

	return fmt.Sprint(status, " ", took)
}

// A store call may last until 4 s after the delivery arrived, at most 2 s
// each: stores that are slow every time still let the event through within the
// bank's 5 s.
func TestStoreLimit_FirstDelivery(t *testing.T) {
	for _, tt := range []struct {
		takes, ranAfter time.Duration
		answer          string
		calls           []string
		reported        string
	}{
		{1100 * time.Millisecond, 3300 * time.Millisecond, "200 4.4s",
			[]string{"Claim 2s", "Has 2s", "Add 1.8s", "Complete 2s"}, ""},
		{slow, 4800 * time.Millisecond, "200 6.7s",
			[]string{"Claim 2s", "Has 2s", "Add 1s", "Complete 2s"},
			"relay: record a queued event: context deadline exceeded\n"},
	} {
		t.Run(tt.takes.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				run := newStoreRun(t, newSlowStores(tt.takes), Options{}, nil)
				assert.Equal(t, tt.answer, run.deliver(stmt("acc", "tx", 1), ""))
				assert.Equal(t, tt.calls, run.stores.took())
				assert.Equal(t, tt.ranAfter, run.ranAfter)
				assert.Equal(t, int32(1), run.events.Load())
				assert.Equal(t, 1, run.log.count())
				assert.Equal(t, tt.reported, run.reported.text())
			})
		})
	}
}

// After a late key the claim and Record.Has share 2 s, but Has has at least
// 0.5 s; the claim is released with 2 s of its own, and nothing is queued.
func TestStoreLimit_LateKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newStoreRun(t, newSlowStores(slow), Options{}, lateKey)
		assert.Equal(t, "503 7.2s", run.deliver(stmt("acc", "tx", 1), "")) // 2.9 + 1.9 + 0.5 + 1.9
		assert.Equal(t, []string{"Claim 2s", "Has 500ms", "Release 2s"}, run.stores.took())
		assert.Contains(t, run.reported.text(), "relay: record check: context deadline exceeded")
		assert.Zero(t, run.events.Load())
		assert.Zero(t, run.log.count())

		// Nothing half done: the bank's repeat to a quick store is handled.
		run.stores.takes = 100 * time.Millisecond
		assert.Equal(t, "200 400ms", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Equal(t, []string{"Claim 2s", "Has 2s", "Add 2s", "Complete 2s"}, run.stores.took())
		assert.Equal(t, int32(1), run.events.Load())
		assert.Equal(t, 1, run.log.count())
	})
}

// A repeat asks the deduper only.
func TestStoreLimit_Repeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stores := newSlowStores(0)
		run := newStoreRun(t, stores, Options{}, nil)
		require.Equal(t, "200 0s", run.deliver(stmt("acc", "tx", 1), ""))
		stores.took()
		stores.takes = slow
		assert.Equal(t, "200 1.9s", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Equal(t, []string{"Claim 2s"}, stores.took())
		assert.Equal(t, int32(1), run.events.Load())
		assert.Equal(t, 1, run.log.count())
	})
}

// An event that waits for a smaller counter is a repeat with a relay's
// calls.
func TestStoreLimit_EventThatWaitsForASmallerCounter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newStoreRun(t, newSlowStores(slow), Options{}, nil)
		assert.Equal(t, "200 3.8s", run.deliver(stmt("acc", "tx", 1), "4"))
		assert.Equal(t, []string{"Claim 2s", "Complete 2s"}, run.stores.took())

		assert.Equal(t, "200 4.8s", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Equal(t, []string{"Claim 2s", "Has 2s", "Add 1s"}, run.stores.took())
		assert.Equal(t, 1, run.log.count())
		assert.Equal(t, int32(1), run.events.Load())
	})
}

// With a late key too, that event shares the limit with the claim, and goes on
// waiting when the limit is over.
func TestStoreLimit_LateEventThatWaitsForASmallerCounter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stores := newSlowStores(0)
		run := newStoreRun(t, stores, Options{}, nil)
		assert.Equal(t, "200 0s", run.deliver(stmt("acc", "tx", 1), "4"))
		stores.took()

		stores.takes = slow
		stores.done["tx"] = true
		late := run.handler(func(o *webhook.Options) {
			o.DedupClaim = slowDeduper{stores}
			lateKey(o)
		})
		start := time.Now()
		assert.Equal(t, http.StatusServiceUnavailable, run.send(late, stmt("acc", "tx", 1), ""))
		assert.Equal(t, 5300*time.Millisecond, time.Since(start))
		assert.Equal(t, []string{"Claim 2s", "Has 500ms"}, stores.took())
		synctest.Wait()
		assert.Zero(t, run.log.count())

		stores.takes = 0
		assert.Equal(t, "200 0s", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Equal(t, 1, run.log.count())
		assert.Equal(t, int32(1), run.events.Load())
	})
}

// Record.Add has at least 1 s, and an event that was queued is relayed
// whatever Add says: the function runs, and a repeat is not relayed again.
func TestStoreLimit_AddAfterTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newStoreRun(t, newSlowStores(slow), Options{}, func(o *webhook.Options) {
			o.DedupClaim, o.NoDedup = nil, true
			lateKey(o)
		})
		assert.Equal(t, "200 5.8s", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Equal(t, []string{"Has 2s", "Add 1s"}, run.stores.took())
		assert.Equal(t, "relay: record a queued event: context deadline exceeded\n", run.reported.text())
		assert.Equal(t, 1, run.log.count())

		assert.Equal(t, "200 0s", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Empty(t, run.stores.took())
		assert.Equal(t, 1, run.log.count())
	})
}

// slowKeys gives the bank's key after a time.
type slowKeys struct {
	bankKeys
	takes time.Duration
}

// lateKey is a key that comes just before the wait for it ends.
func lateKey(o *webhook.Options) { o.Keys = slowKeys{takes: 2900 * time.Millisecond} }

func (k slowKeys) ServerKey(ctx context.Context) (*bank.ServerKey, error) {
	time.Sleep(k.takes)

	return k.bankKeys.ServerKey(ctx)
}

// The waits for the bank's key and for the owner's client-info are no store
// calls: they use up nothing of the 2 s, and the function starts within the
// bank's 5 s.
func TestStoreLimit_WaitsAreNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The key comes at 2 s, the claim at 2.7 s, client-info at 2.95 s.
		run := newStoreRun(t, newSlowStores(700*time.Millisecond), Options{Owner: slowInfo(250 * time.Millisecond)},
			func(o *webhook.Options) { o.Keys = slowKeys{takes: 2 * time.Second} })
		assert.Equal(t, "200 5.05s", run.deliver(stmt("card", "tx", 1), ""))
		assert.Equal(t, []string{"Claim 2s", "Has 1.3s", "Add 1s", "Complete 2s"}, run.stores.took())
		assert.Equal(t, 4350*time.Millisecond, run.ranAfter)
		assert.Equal(t, 1, run.log.count())
	})
}

// A store that ignores its context is waited for, and its answers count.
func TestStoreLimit_StoreThatIgnoresItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stores := newSlowStores(2500 * time.Millisecond)
		stores.ignoreCtx = true
		run := newStoreRun(t, stores, Options{}, nil)
		assert.Equal(t, "200 10s", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Equal(t, 1, run.log.count())
		assert.Equal(t, int32(1), run.events.Load())
		assert.Empty(t, run.reported.text())
	})
}

// The deduper of an event of an unknown type for OnUnknownType wraps the
// application's: its claim counts once.
func TestStoreLimit_UnknownType(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newStoreRun(t, newSlowStores(500*time.Millisecond), Options{}, func(o *webhook.Options) {
			o.OnUnknownEvent = nil
			o.OnUnknownType = func(context.Context, []byte) {}
			lateKey(o)
		})
		assert.Equal(t, "200 4.9s", run.deliver(`{"type":"New","data":{"account":"acc"}}`, ""))
		assert.Equal(t, []string{"Claim 2s", "Has 1.5s", "Add 1s", "Complete 2s"}, run.stores.took())
	})
}

// OnUnknownType cannot ask for another delivery, so it runs although the
// deduper hung, and the relay's Record still has its time.
func TestStoreLimit_UnknownTypeWithADeduperThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		deduper, runs := newSlowStores(time.Hour), 0
		run := newStoreRun(t, newSlowStores(slow), Options{}, func(o *webhook.Options) {
			o.DedupClaim = slowDeduper{deduper}
			o.OnUnknownEvent = nil
			o.OnUnknownType = func(context.Context, []byte) { runs++ }
		})
		assert.Equal(t, "200 4.9s", run.deliver(`{"type":"New","data":{"account":"acc"}}`, ""))
		assert.Equal(t, []string{"Claim 2s"}, deduper.took())
		assert.Equal(t, []string{"Has 2s", "Add 1s"}, run.stores.took())
		assert.Equal(t, 1, runs)
		assert.Equal(t, 1, run.log.count())
	})
}

// hungTokens is a DedupToken store that does not answer: the claim may have
// been taken, so it is released.
type hungTokens struct{ *slowStores }

func (s hungTokens) Claim(ctx context.Context, _ string) (webhook.ClaimState, string, error) {
	return 0, "token", s.call(ctx, "Claim")
}

func (s hungTokens) Complete(ctx context.Context, _, _ string) error { return s.call(ctx, "Complete") }
func (s hungTokens) Release(ctx context.Context, _, _ string) error  { return s.call(ctx, "Release") }

// Record.Has has at least 0.5 s, however long the deduper took, so a quick
// Record lets the event through.
func TestStoreLimit_HasAfterTheLimit(t *testing.T) {
	const unknown = `{"type":"New","data":{"account":"acc"}}`
	unknownType := func(change ...func(*webhook.Options)) func(*webhook.Options) {
		return func(o *webhook.Options) {
			onUnknown := o.OnUnknownEvent
			o.OnUnknownEvent = nil
			o.OnUnknownType = func(ctx context.Context, body []byte) { _ = onUnknown(ctx, body) }
			for _, c := range change {
				c(o)
			}
		}
	}
	for name, tt := range map[string]struct {
		body    string
		deduper *slowStores
		change  func(*webhook.Options, *slowStores)
		answer  string
		calls   []string
	}{
		"claim and release hang": {
			unknown, newSlowStores(time.Hour),
			func(o *webhook.Options, s *slowStores) {
				o.DedupClaim, o.DedupToken = nil, hungTokens{s}
				unknownType()(o)
			},
			"200 4.8s", []string{"Claim 2s", "Release 2s"},
		},
		"claim and release hang, late key": {
			unknown, newSlowStores(time.Hour),
			func(o *webhook.Options, s *slowStores) {
				o.DedupClaim, o.DedupToken = nil, hungTokens{s}
				unknownType(lateKey)(o)
			},
			"200 7.7s", []string{"Claim 2s", "Release 2s"},
		},
		"claim hangs, late key": {
			unknown, newSlowStores(time.Hour),
			func(o *webhook.Options, s *slowStores) { o.DedupClaim = slowDeduper{s}; unknownType(lateKey)(o) },
			"200 5.7s", []string{"Claim 2s"},
		},
		"the deduper ignores its context": {
			stmt("acc", "tx", 1), &slowStores{takes: 4050 * time.Millisecond, ignoreCtx: true, done: map[string]bool{}},
			func(o *webhook.Options, s *slowStores) { o.DedupClaim = slowDeduper{s} },
			"200 8.9s", []string{"Claim 2s", "Complete 2s"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				run := newStoreRun(t, newSlowStores(400*time.Millisecond), Options{},
					func(o *webhook.Options) { tt.change(o, tt.deduper) })
				assert.Equal(t, tt.answer, run.deliver(tt.body, ""))
				assert.Equal(t, tt.calls, tt.deduper.took())
				assert.Equal(t, []string{"Has 500ms", "Add 1s"}, run.stores.took())
				assert.Equal(t, int32(1), run.events.Load())
				assert.Equal(t, 1, run.log.count())
			})
		})
	}
}

// laterForward passes an event on after the handler has gone on, with the
// context the handler gave it.
type laterForward struct {
	*Relay
	later func() error
}

func (l *laterForward) Forward(ctx context.Context, d *webhook.RelayDelivery) error {
	l.later = func() error { return l.Relay.Forward(ctx, d) }

	return nil
}

// The limit ends with the handler's call of the relay: a Forward made later
// with its context has one of its own, each time.
func TestStoreLimit_ForwardAfterTheDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stores := newSlowStores(slow)
		later := &laterForward{}
		run := newStoreRun(t, stores, Options{}, func(o *webhook.Options) {
			later.Relay = o.Relay.(*Relay)
			o.Relay = later
			lateKey(o)
		})
		assert.Equal(t, "200 6.7s", run.deliver(stmt("acc", "tx", 1), ""))
		assert.Equal(t, []string{"Claim 2s", "Complete 2s"}, stores.took())

		stores.takes = time.Hour
		for range 2 {
			require.ErrorIs(t, later.later(), context.DeadlineExceeded)
			assert.Equal(t, []string{"Has 2s"}, stores.took())
		}
		stores.takes = 500 * time.Millisecond
		require.NoError(t, later.later())
		assert.Equal(t, []string{"Has 2s", "Add 1.5s"}, stores.took())
		synctest.Wait()
		assert.Equal(t, 1, run.log.count())
	})
}

// The limit is of the calls before OnEvent: a relay that OnEvent calls itself
// has one of its own.
func TestStoreLimit_EndsBeforeOnEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stores := newSlowStores(500 * time.Millisecond)
		other := newRelay(t, Options{Record: slowRecordStore{stores}}, &attemptLog{answer: answerWith(ok200)})
		t.Cleanup(func() { shutdownNow(t, other) })
		body := stmt("acc", "tx", 1)
		run := newStoreRun(t, stores, Options{}, func(o *webhook.Options) {
			o.OnEvent = func(ctx context.Context, _ *webhook.Response) error {
				stores.took()
				stores.recorded = map[string]bool{}

				return other.Forward(ctx, delivery(t, body))
			}
			lateKey(o)
		})
		assert.Equal(t, "200 5.9s", run.deliver(body, ""))
		assert.Equal(t, []string{"Has 2s", "Add 2s", "Complete 2s"}, stores.took())
	})
}

// An event at the limit of relays whose OnEvent fails is relayed when it comes
// again with a smaller counter. It then waits for nothing more: a repeat does
// not need Record.
func TestStoreLimit_RepeatOfARelayedEventDoesNotNeedRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stores := newSlowStores(0)
		run := newStoreRun(t, stores, Options{}, nil)
		body := stmt("acc", "tx", 1)
		run.result = errors.New("database is down")
		assert.Equal(t, http.StatusInternalServerError, run.send(run.h, body, "4"))
		assert.Zero(t, run.log.count())

		run.result = nil
		assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		synctest.Wait()
		assert.Equal(t, 1, run.log.count())

		stores.recordError = errors.New("store is down")
		assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		synctest.Wait()
		assert.Equal(t, 1, run.log.count())
		assert.Equal(t, int32(2), run.events.Load())
	})
}
