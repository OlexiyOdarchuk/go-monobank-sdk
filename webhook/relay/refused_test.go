package relay

import (
	"context"
	"net/http"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	noLongerFilter = " (the target's filter no longer lets them through)\n"
	noLongerScope  = " (the key's scope no longer lets them through)\n"
)

// spreadQueue is a relay whose target answers 503 until ok is set, with
// events sent 10 s apart: their retries are due at 60, 70, 80 s and so on
// after the first. It returns right after the last event.
func spreadQueue(t *testing.T, events int) (r *Relay, tg *target, key, id string, ok *bool, log *errs) {
	t.Helper()
	r, key, id, w := heldKeyTarget(t, 1)
	w.letGo()
	r.api.write = func(string, []byte) error { return nil }
	ok, log = new(bool), &errs{}
	r.onError = log.add
	r.send = func(context.Context, *target, *forward) outcome {
		if *ok {
			return ok200
		}

		return classify(503)
	}
	tg = r.registrations(false)[0].target
	for i := range events {
		if i > 0 {
			time.Sleep(10 * time.Second)
		}
		bankSends(t, r, "jar", string(rune('1'+i)))
		synctest.Wait()
	}
	require.Equal(t, queue{waiting: events, running: true}, queueOf(tg))

	return r, tg, key, id, ok, log
}

func setFilter(t *testing.T, r *Relay, key string, tg *target, filter string) {
	t.Helper()
	require.Equal(t, http.StatusOK,
		call(t, r.APIHandler(), http.MethodPatch, pathTargets+"/"+tg.id, key, `{"filter":`+filter+`}`).Code)
}

func setScope(t *testing.T, r *Relay, id, account string) {
	t.Helper()
	_, err := r.UpdateKey(context.Background(), id, KeyUpdate{Scope: &Filter{Accounts: []string{account}}})
	require.NoError(t, err)
}

func droppedFrom(tg *target, n string) string {
	return "relay: events dropped from the queue of target " + tg.id + ": " + n
}

// What a changed filter or scope no longer lets through is one report, once
// the last of it is dropped, however far apart the retries are due.
func TestEventsAChangeNoLongerLetsThroughAreOneReport(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(t *testing.T, r *Relay, tg *target, key, id string)
		why    string
	}{
		"filter": {func(t *testing.T, r *Relay, tg *target, key, _ string) {
			setFilter(t, r, key, tg, `{"direction":"debit"}`)
		}, noLongerFilter},
		"scope": {func(t *testing.T, r *Relay, _ *target, _, id string) {
			setScope(t, r, id, "other")
		}, noLongerScope},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, tg, key, id, _, log := spreadQueue(t, 3)
				tt.change(t, r, tg, key, id)
				time.Sleep(55 * time.Second) // 75 s: two of them were due
				synctest.Wait()
				assert.Equal(t, queue{waiting: 1, dropped: 2, running: true}, queueOf(tg))
				assert.Empty(t, log.text(), "the last is still to come")
				time.Sleep(5 * time.Second)
				synctest.Wait()
				assert.Equal(t, droppedFrom(tg, "3")+tt.why, log.text())
				assert.Equal(t, queue{dropped: 3}, queueOf(tg))
				time.Sleep(time.Hour)
				shutdownNow(t, r)
				assert.Equal(t, droppedFrom(tg, "3")+tt.why, log.text(), "once")
			})
		})
	}
}

// A filter and a scope are two changes, each with its own number.
func TestEventsDroppedByAFilterAndByAScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, key, id, _, log := spreadQueue(t, 3)
		setScope(t, r, id, "other")
		time.Sleep(45 * time.Second) // the first was due
		setFilter(t, r, key, tg, `{"accounts":["other"],"direction":"debit"}`)
		setScope(t, r, id, "jar")
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, droppedFrom(tg, "1")+noLongerScope+droppedFrom(tg, "2")+noLongerFilter, log.text())
		shutdownNow(t, r)
	})
}

// A filter widened again before a retry is due saves the event. What was
// dropped until then is reported once the target has nothing left to do.
func TestFilterWidenedBeforeTheRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, key, _, ok, log := spreadQueue(t, 3)
		*ok = true
		setFilter(t, r, key, tg, `{"direction":"debit"}`)
		time.Sleep(45 * time.Second)
		setFilter(t, r, key, tg, `{}`)
		synctest.Wait()
		assert.Empty(t, log.text())
		time.Sleep(5 * time.Second)
		synctest.Wait()
		assert.Equal(t, queue{waiting: 1, delivered: 1, dropped: 1, running: true}, queueOf(tg))
		assert.Empty(t, log.text(), "one is still waiting")
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, queue{delivered: 2, dropped: 1}, queueOf(tg))
		assert.Equal(t, droppedFrom(tg, "1")+noLongerFilter, log.text())
		shutdownNow(t, r)
	})
}

// The retry of an attempt in flight at the time of the change belongs to its
// report too.
func TestReportOfAChangeWaitsForAnAttemptInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, key, _, _, log := spreadQueue(t, 1)
		time.Sleep(58 * time.Second)
		r.send = func(context.Context, *target, *forward) outcome {
			time.Sleep(4 * time.Second)

			return classify(503)
		}
		bankSends(t, r, "jar", "slow")
		synctest.Wait()
		setFilter(t, r, key, tg, `{"direction":"debit"}`)
		time.Sleep(3 * time.Second) // the first was due, the slow one is being sent
		synctest.Wait()
		assert.EqualValues(t, 1, queueOf(tg).dropped)
		assert.Empty(t, log.text())
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, droppedFrom(tg, "2")+noLongerFilter, log.text())
		shutdownNow(t, r)
	})
}

// So does a delivery that was taken from the queue, and whose attempt has
// not looked at the filter yet.
func TestReportOfAChangeWaitsForADeliveryJustTaken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, key, _, _, log := spreadQueue(t, 2)
		tg.mu.Lock()
		j := tg.take(1)
		tg.mu.Unlock()
		r.wg.Add(1)
		setFilter(t, r, key, tg, `{"direction":"debit"}`)
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.EqualValues(t, 1, queueOf(tg).dropped)
		assert.Empty(t, log.text())
		r.attempt(tg, j)
		assert.Equal(t, droppedFrom(tg, "2")+noLongerFilter, log.text())
		shutdownNow(t, r)
	})
}

// A sum that still waits for more is reported when the target closes, and
// when the relay stops.
func TestSumIsReportedWhenTheTargetCloses(t *testing.T) {
	for name, tt := range map[string]struct {
		end  func(t *testing.T, r *Relay, tg *target, key, id string)
		rest func(tg *target) string
	}{
		"removed": {func(t *testing.T, r *Relay, tg *target, key, id string) {
			removeTarget(t, r, key, id, tg.id)
		}, func(tg *target) string { return droppedFrom(tg, "2") + " (the target was removed)\n" }},
		"paused": {func(t *testing.T, r *Relay, tg *target, key, id string) {
			pauseTarget(t, r, key, id, tg.id)
		}, func(tg *target) string { return droppedFrom(tg, "2") + " (the target was paused)\n" }},
		"revoked": {func(t *testing.T, r *Relay, tg *target, key, id string) {
			revokeForTarget(t, r, key, id, tg.id)
		}, func(tg *target) string { return droppedFrom(tg, "2") + " (the key was revoked or expired)\n" }},
		"Shutdown": {func(t *testing.T, r *Relay, _ *target, _, _ string) {
			shutdownNow(t, r)
		}, func(tg *target) string {
			return "relay: 2 deliveries to " + tg.host + " not sent before Shutdown ended were dropped\n"
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, tg, key, id, _, log := spreadQueue(t, 3)
				setFilter(t, r, key, tg, `{"direction":"debit"}`)
				time.Sleep(45 * time.Second)
				synctest.Wait()
				require.Empty(t, log.text())
				tt.end(t, r, tg, key, id)
				synctest.Wait()
				want := droppedFrom(tg, "1") + noLongerFilter + tt.rest(tg)
				assert.Equal(t, want, log.text())
				assert.Equal(t, queue{dropped: 3}, queueOf(tg))
				shutdownNow(t, r)
				assert.Equal(t, want, log.text(), "once")
			})
		})
	}
}

// A target may never be idle: a sum does not wait longer than the retries of
// one change take.
func TestSumDoesNotWaitForEver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, key, _, ok, log := spreadQueue(t, 1)
		setFilter(t, r, key, tg, `{"direction":"debit"}`)
		f := &forward{event: readEvent([]byte(stmt("jar", "later", 5)))}
		tg.mu.Lock()
		tg.push(&job{fwd: f, notBefore: time.Now().Add(time.Hour)})
		tg.mu.Unlock()
		time.Sleep(time.Minute)
		synctest.Wait()
		require.EqualValues(t, 1, queueOf(tg).dropped)
		*ok = true
		attempt := func(id string) {
			body := `{"type":"StatementItem","data":{"account":"jar","statementItem":{"id":"` + id + `","amount":-5}}}`
			require.NoError(t, r.Forward(context.Background(), delivery(t, body)))
			synctest.Wait()
		}
		time.Sleep(605*time.Second - 1)
		attempt("a")
		assert.Empty(t, log.text())
		time.Sleep(1)
		attempt("b")
		assert.Equal(t, droppedFrom(tg, "1")+noLongerFilter, log.text())
		assert.EqualValues(t, 2, queueOf(tg).delivered)
		shutdownNow(t, r)
	})
}

// OnError holds up neither the target's queue nor a change of it, and may
// make one.
func TestOnErrorOfASumHoldsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, key, _, ok, _ := spreadQueue(t, 1)
		release, entered := make(chan struct{}), false
		r.onError = func(error) {
			entered = true
			setFilter(t, r, key, tg, `{}`)
			<-release
		}
		setFilter(t, r, key, tg, `{"direction":"debit"}`)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.True(t, entered)
		*ok = true
		bankSends(t, r, "jar", "next")
		synctest.Wait()
		assert.EqualValues(t, 1, queueOf(tg).delivered)
		close(release)
		shutdownNow(t, r)
	})
}

// A revocation that begins while the worker waits to drop the queue of the
// expired key decides about it: if it cannot be saved the key is back.
func TestRevocationBeginsBeforeAnExpiredKeyIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, id, w, _, log := expiringQueue(t)
		issued, revoked := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := r.IssueKey(context.Background(), KeyRequest{})
			issued <- err
		}()
		<-w.started
		time.Sleep(2 * time.Minute) // the worker waits for that change
		go func() { revoked <- r.RevokeKey(context.Background(), id) }()
		synctest.Wait()
		w.results <- nil
		require.NoError(t, <-issued)
		<-w.started // the revocation is being saved
		synctest.Wait()
		assert.Empty(t, log.text())
		assert.Len(t, r.registrations(false), 1)
		assert.Equal(t, queue{waiting: 3, running: true}, queueOf(tg))
		w.results <- errState
		require.ErrorIs(t, <-revoked, errState)
		synctest.Wait()
		assert.Equal(t, expiredQueue(tg), log.text(), "the key is back, and expired")
		w.letGo()
		shutdownNow(t, r)
	})
}

// The worker leaves the queue of an expired key alone while it is on hold:
// asking for the lock of the changes again and again would be a busy loop.
func TestExpiredKeyOfAHeldTargetIsLeftAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, id, w, _, log := expiringQueue(t)
		a := r.api
		// As RevokeKey does before it has the lock of the changes.
		a.mu.Lock()
		k := a.keys[id]
		delete(a.keys, id)
		a.revoked[id] = k
		tg.hold()
		a.mu.Unlock()
		// Not longer, and no synctest.Wait: a busy worker would stop the
		// clock.
		time.Sleep(time.Minute)
		busy := false
		for range 20_000 {
			select {
			case a.changing <- struct{}{}:
				<-a.changing
			default:
				busy = true
			}
			runtime.Gosched()
		}
		assert.False(t, busy, "the worker takes the lock of the changes")
		a.mu.Lock()
		delete(a.revoked, id)
		a.keys[id] = k
		tg.release()
		a.mu.Unlock()
		synctest.Wait()
		assert.Equal(t, expiredQueue(tg), log.text())
		w.letGo()
		shutdownNow(t, r)
	})
}

// A warning of the change that adds the adopted target, too, is reported
// once another adoption may run.
func TestOnErrorOfASuccessfulAdoptionMayAdopt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := adminRelay(t)
		fakeTargets(t, r)
		r.api.stateFile = "state"
		r.api.write = func(string, []byte) error { return &dirSyncError{err: errState} }
		b := &adoptionBank{url: adoptedURL}
		calls := 0
		r.api.report = func(err error) {
			calls++
			assert.ErrorContains(t, err, "could not be synced")
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			assert.NoError(t, r.AdoptExisting(ctx, b))
		}
		require.NoError(t, r.AdoptExisting(t.Context(), b))
		assert.Equal(t, 1, calls)
		shutdownNow(t, r)
	})
}
