package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// hopsRun is a webhook.Handler with a relay whose attempts are recorded.
type hopsRun struct {
	t      *testing.T
	h      http.Handler
	r      *Relay
	log    *attemptLog
	events atomic.Int32
	result error
}

func newHopsRun(t *testing.T, opts Options, change func(*webhook.Options)) *hopsRun {
	t.Helper()
	run := &hopsRun{t: t, log: &attemptLog{answer: answerWith(outcome{kind: delivered})}}
	run.r = newRelay(t, opts, run.log)
	run.h = run.handler(change)

	return run
}

func (run *hopsRun) handler(change func(*webhook.Options)) http.Handler {
	run.t.Helper()
	count := func() error { run.events.Add(1); return run.result }
	o := webhook.Options{
		Keys: bankKeys{}, Relay: run.r,
		OnEvent:        func(context.Context, *webhook.Response) error { return count() },
		OnUnparsed:     func(context.Context, *webhook.Unparsed) error { return count() },
		OnUnknownEvent: func(context.Context, []byte) error { return count() },
	}
	if change != nil {
		change(&o)
	}
	h, err := webhook.NewHandler(run.t.Context(), o)
	require.NoError(run.t, err)

	return h
}

// send is a delivery of body that went through hops relays, "" for none.
func (run *hopsRun) send(h http.Handler, body, hops string) int {
	run.t.Helper()
	req := fromBank(run.t, body)
	if hops != "" {
		req.Header.Set(HopsHeader, hops)
	}

	return serveBank(h, req)
}

// An event not passed on because of its counter is passed on when it comes
// again with a smaller one: once, and the application's functions do not run
// for it again.
func TestEventIsPassedOnWhenItComesAgainWithASmallerCounter(t *testing.T) {
	for name, change := range map[string]func(*webhook.Options){
		"default deduper": nil,
		"DedupContext":    func(o *webhook.Options) { o.DedupContext = memoryRecord{webhook.NewMemoryDeduper(8)} },
		"DedupToken":      func(o *webhook.Options) { o.DedupToken = webhook.NewMemoryDeduper(8) },
		"unrecorded":      func(o *webhook.Options) { o.DedupContext = failingAdd{} },
	} {
		for kind, body := range map[string]string{
			"statement": stmt("acc", "tx1", -100),
			"unparsed":  `{"type":"StatementItem","data":{"account":"acc"}}`,
			"unknown":   `{"type":"Later","data":{"account":"acc"}}`,
		} {
			for _, far := range []string{"4", "999999999", "x"} {
				t.Run(name+"/"+kind+"/"+far, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						run := newHopsRun(t, Options{}, change)
						for range 2 {
							assert.Equal(t, http.StatusOK, run.send(run.h, body, far))
						}
						synctest.Wait()
						assert.Zero(t, run.log.count(), "at the limit")
						for _, hops := range []string{"2", "2", "", far, "1"} {
							assert.Equal(t, http.StatusOK, run.send(run.h, body, hops))
						}
						synctest.Wait()
						require.Equal(t, 1, run.log.count(), "once")
						assert.Equal(t, 3, run.log.forwards[0].hops, "the counter it came with, plus one")
						assert.Equal(t, body, string(run.log.forwards[0].body))
						assert.EqualValues(t, 1, run.events.Load(), "the application's function")
					})
				})
			}
		}
	}
}

// failingAdd is a store that answers and cannot record.
type failingAdd struct{}

func (failingAdd) Has(context.Context, string) (bool, error) { return false, nil }
func (failingAdd) Add(context.Context, string) error         { return errors.New("read only") }

// The event may come first through a relay and then from the bank, at two
// addresses that share the deduper and the relay.
func TestCounterIsRememberedForEveryHandlerOfTheRelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := memoryRecord{webhook.NewMemoryDeduper(8)}
		shared := func(o *webhook.Options) { o.DedupContext = store }
		run := newHopsRun(t, Options{}, shared)
		second := run.handler(shared)
		body := stmt("acc", "tx1", -100)
		assert.Equal(t, http.StatusOK, run.send(run.h, body, "4"))
		assert.Equal(t, http.StatusOK, run.send(second, body, ""))
		assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		synctest.Wait()
		assert.Equal(t, 1, run.log.count())
		assert.EqualValues(t, 1, run.events.Load())
	})
}

// Relays pointed at each other: what was passed on once is not passed on
// again, whatever its counter is then.
func TestLoopStillEnds(t *testing.T) {
	for name, change := range map[string]func(*webhook.Options){
		"deduper": nil,
		"NoDedup": func(o *webhook.Options) { o.NoDedup = true },
	} {
		for _, counters := range [][]string{{"", "2", "4", "1", "4", ""}, {"4", "", "2", "4", "1", "5", ""}} {
			t.Run(fmt.Sprint(name, counters), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					run := newHopsRun(t, Options{}, change)
					body := stmt("acc", "tx1", -100)
					for _, hops := range counters {
						assert.Equal(t, http.StatusOK, run.send(run.h, body, hops))
					}
					synctest.Wait()
					assert.Equal(t, 1, run.log.count())
					assert.Zero(t, run.r.held.Len(), "nothing is left to be passed on")
				})
			})
		}
	}
}

// An event that another relay with the same Record has passed on, or that this
// one has, is no longer one to pass on: its repeats do not ask the Record.
func TestEventPassedOnElsewhereIsForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		record := &fakeRecord{}
		run := newHopsRun(t, Options{Record: record}, nil)
		other := newHopsRun(t, Options{Record: record}, nil)
		body := stmt("acc", "tx1", -100)
		assert.Equal(t, http.StatusOK, run.send(run.h, body, "4"))
		assert.Equal(t, http.StatusOK, other.send(other.h, body, ""))
		assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		assert.Zero(t, run.r.held.Len())
		asked := record.has
		record.hasErr = errors.New("store down")
		assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		assert.Equal(t, asked, record.has)
		synctest.Wait()
		assert.Zero(t, run.log.count())
		assert.Equal(t, 1, other.log.count())
	})
	synctest.Test(t, func(t *testing.T) {
		run := newHopsRun(t, Options{}, nil)
		d := delivery(t, stmt("acc", "tx1", -100))
		require.NoError(t, run.r.Forward(t.Context(), d))
		run.r.held.Add(recordKey(d))
		require.NoError(t, run.r.Forward(t.Context(), d))
		assert.Zero(t, run.r.held.Len())
	})
}

// ownForward is an application's type with a Forward of its own.
type ownForward struct {
	*Relay
	calls int
}

func (o *ownForward) Forward(ctx context.Context, d *webhook.RelayDelivery) error {
	o.calls++

	return o.Relay.Forward(ctx, d)
}

// Such a Forward is called for new events only, and an event it gave to the
// relay is still passed on once when it comes again with a smaller counter.
func TestOwnForwardIsCalledForNewEventsOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newHopsRun(t, Options{}, nil)
		own := &ownForward{Relay: run.r}
		h := run.handler(func(o *webhook.Options) { o.Relay = own })
		for n, counters := range [][]string{{"", "", "1"}, {"4", "4", "", ""}} {
			for _, hops := range counters {
				assert.Equal(t, http.StatusOK, run.send(h, stmt("acc", fmt.Sprint("tx", n), -100), hops))
			}
			assert.Equal(t, n+1, own.calls)
		}
		synctest.Wait()
		assert.Equal(t, 2, run.log.count())
		assert.EqualValues(t, 2, run.events.Load())
	})
}

// An ordinary repeat is not passed on by a relay that has no memory of the
// event, such as after a restart.
func TestRepeatUnknownToTheRelayIsNotPassedOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := memoryRecord{webhook.NewMemoryDeduper(8)}
		shared := func(o *webhook.Options) { o.DedupContext = store }
		body := stmt("acc", "tx1", -100)
		assert.Equal(t, http.StatusOK, (&hopsRun{t: t}).send(newHopsRun(t, Options{}, shared).h, body, ""))
		restarted := newHopsRun(t, Options{}, shared)
		assert.Equal(t, http.StatusOK, restarted.send(restarted.h, body, ""))
		synctest.Wait()
		assert.Zero(t, restarted.log.count())
		assert.Zero(t, restarted.events.Load())
	})
}

// The function failed the first time: the redelivery is processed and passed
// on, and the one after it is a repeat.
func TestCounterAndAFailedHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newHopsRun(t, Options{}, nil)
		body := stmt("acc", "tx1", -100)
		run.result = errors.New("down")
		assert.Equal(t, http.StatusInternalServerError, run.send(run.h, body, "4"))
		run.result = nil
		for range 2 {
			assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		}
		synctest.Wait()
		assert.EqualValues(t, 2, run.events.Load())
		assert.Equal(t, 1, run.log.count())
	})
}

// While the relay cannot take the event the answer is an error, as for a new
// one, and a later delivery is still passed on.
func TestRepeatThatCannotBePassedOnComesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		record := &fakeRecord{}
		run := newHopsRun(t, Options{Record: record}, nil)
		body := stmt("acc", "tx1", -100)
		assert.Equal(t, http.StatusOK, run.send(run.h, body, "4"))
		record.hasErr = errors.New("store down")
		assert.Equal(t, http.StatusServiceUnavailable, run.send(run.h, body, ""))
		record.hasErr = nil
		assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		synctest.Wait()
		assert.Equal(t, 1, run.log.count())
		assert.EqualValues(t, 1, run.events.Load())
	})
}

func TestManyRepeatsWithASmallerCounterPassTheEventOnOnce(t *testing.T) {
	run := newHopsRun(t, Options{}, nil)
	const events = 20
	for n := range events {
		body := stmt("acc", fmt.Sprint("tx", n), -100)
		assert.Equal(t, http.StatusOK, run.send(run.h, body, "4"))
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() { assert.Equal(t, http.StatusOK, run.send(run.h, body, "1")) })
		}
		wg.Wait()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, run.r.Shutdown(ctx))
	assert.Equal(t, events, run.log.count())
	assert.EqualValues(t, events, run.events.Load())
}

// What is remembered is bounded: the event used longest ago is forgotten.
func TestRememberedCountersAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newHopsRun(t, Options{}, nil)
		for n := range heldCapacity + 1 {
			require.NoError(t, run.r.Forward(t.Context(), delivery(t, stmt("acc", fmt.Sprint("tx", n), -1), "4")))
		}
		assert.Equal(t, heldCapacity, run.r.held.Len())
		repeat := func(n int) {
			body := stmt("acc", fmt.Sprint("tx", n), -1)
			assert.Equal(t, http.StatusOK, run.send(run.h, body, "4"), "recorded by the handler")
			assert.Equal(t, http.StatusOK, run.send(run.h, body, ""))
		}
		repeat(heldCapacity)
		synctest.Wait()
		assert.Equal(t, 1, run.log.count())
		assert.Equal(t, heldCapacity-1, run.r.held.Len(), "forgotten once it is passed on")
	})
}

// A delivery whose signature is missing, malformed or of another key leaves
// nothing in the deduper, the record or the relay, whatever its counter.
func TestUnsignedDeliveryLeavesNoTraceWhateverItsCounter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		deduper, record := webhook.NewMemoryDeduper(8), webhook.NewMemoryDeduper(8)
		run := newHopsRun(t, Options{Record: memoryRecord{record}}, func(o *webhook.Options) { o.Dedup = deduper })
		body := stmt("acc", "tx1", -100)
		refuse := func() {
			for _, sign := range []string{"", "AAAA", "not base64!", bankSign(t, body+" ")} {
				for _, hops := range []string{"", "4"} {
					req := fromBank(t, body)
					req.Header.Set("X-Sign", sign)
					if hops != "" {
						req.Header.Set(HopsHeader, hops)
					}
					assert.Equal(t, http.StatusUnauthorized, serveBank(run.h, req), sign)
				}
			}
		}
		refuse()
		assert.Zero(t, deduper.Len()+record.Len()+run.r.memory.Len()+run.r.held.Len())
		assert.Equal(t, http.StatusOK, run.send(run.h, body, "4"))
		refuse()
		synctest.Wait()
		assert.Zero(t, run.log.count())
		assert.Zero(t, run.events.Load()-1)
		assert.Equal(t, 1, run.r.held.Len(), "still to be passed on")
	})
}

// A relay key that pulls gets such an event too, once.
func TestPullGetsAnEventThatComesAgainWithASmallerCounter(t *testing.T) {
	r, key, _ := pullRelay(t, APIOptions{}, nil)
	run := &hopsRun{t: t, r: r}
	h := run.handler(nil)
	assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "").Code)
	body := stmt("jar", "tx1", 100)
	for _, hops := range []string{"4", "", ""} {
		assert.Equal(t, http.StatusOK, run.send(h, body, hops))
	}
	got := pullNow(t, r, key, "")
	assert.Equal(t, http.StatusOK, got.Code)
	assert.Equal(t, body, got.Body.String())
	assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "after="+cursorOf(got)).Code)
}
