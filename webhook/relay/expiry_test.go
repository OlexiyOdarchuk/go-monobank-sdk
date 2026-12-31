package relay

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// expiringQueue is a relay whose key expires in a second, with three events
// waiting for a retry at its target, due in 60 s.
func expiringQueue(t *testing.T) (r *Relay, tg *target, id string, w *heldWrites, l *attemptLog, log *errs) {
	t.Helper()
	r, _, id, w = heldKeyTarget(t, 1)
	l = &attemptLog{answer: func(_ context.Context, n int) outcome {
		if n <= 3 {
			return classify(503)
		}

		return ok200
	}}
	r.send = l.send
	log = &errs{}
	r.onError = log.add
	write := r.api.write
	r.api.write = func(string, []byte) error { return nil }
	for _, event := range []string{"1", "2", "3"} {
		bankSends(t, r, "jar", event)
	}
	_, err := r.UpdateKey(context.Background(), id, KeyUpdate{ExpiresAt: ptr(time.Now().Add(time.Second))})
	require.NoError(t, err)
	synctest.Wait()
	r.api.write = write
	tg = r.registrations(false)[0].target
	require.Equal(t, queue{waiting: 3, running: true}, queueOf(tg))

	return r, tg, id, w, l, log
}

// queue is what a target has waiting and what came of the rest.
type queue struct {
	waiting            int
	delivered, dropped uint64
	running            bool
}

func queueOf(tg *target) queue {
	tg.mu.Lock()
	defer tg.mu.Unlock()

	return queue{len(tg.waiting), tg.delivered, tg.dropped, tg.running}
}

func expiredQueue(tg *target) string {
	return "relay: events dropped from the queue of target " + tg.id + ": 3 (the key was revoked or expired)\n"
}

// The first delivery due after the key expired drops the whole queue, with
// one report, though nobody changes a key or a target. Nothing is written.
func TestQueueOfAnExpiredKeyIsReportedWhenADeliveryIsDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, _, w, l, log := expiringQueue(t)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		assert.Equal(t, expiredQueue(tg), log.text())
		assert.Zero(t, w.count)
		assert.Equal(t, 3, l.count())
		assert.Equal(t, queue{dropped: 3}, queueOf(tg))
		assert.Empty(t, r.registrations(false))

		w.letGo()
		_, err := r.IssueKey(context.Background(), KeyRequest{})
		require.NoError(t, err)
		assert.Equal(t, expiredQueue(tg), log.text(), "reported once")
		shutdownNow(t, r)
	})
}

// A delivery that is due while a change is being saved waits for it: the
// change may give the key more time, and then the whole queue is sent.
func TestDueDeliveryOfAnExpiredKeyWaitsForTheChange(t *testing.T) {
	extend := func(r *Relay, id string) error {
		_, err := r.UpdateKey(context.Background(), id, KeyUpdate{ExpiresAt: ptr(time.Now().Add(time.Hour))})

		return err
	}
	issue := func(r *Relay, _ string) error {
		_, err := r.IssueKey(context.Background(), KeyRequest{})

		return err
	}
	for name, tt := range map[string]struct {
		change func(r *Relay, id string) error
		save   error
		sent   bool
	}{
		"more time":                 {extend, nil, true},
		"more time, not saved":      {extend, errState, false},
		"another change":            {issue, nil, false},
		"another change, not saved": {issue, errState, false},
	} {
		for _, taken := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", a delivery taken"}[taken], func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r, tg, id, w, l, log := expiringQueue(t)
					changed := make(chan error, 1)
					go func() { changed <- tt.change(r, id) }()
					<-w.started
					var j *job
					if taken {
						// As the worker does; the attempt has not looked at
						// the key yet.
						tg.mu.Lock()
						j = tg.take(0)
						tg.mu.Unlock()
						r.wg.Add(1)
					}
					time.Sleep(2 * time.Minute)
					if taken {
						r.attempt(tg, j)
					}
					synctest.Wait()
					assert.Equal(t, 3, l.count(), "nothing is sent for an expired key")
					assert.Empty(t, log.text())
					assert.Equal(t, 3, queueOf(tg).waiting)

					w.results <- tt.save
					require.ErrorIs(t, <-changed, tt.save)
					synctest.Wait()
					if tt.sent {
						assert.Equal(t, 6, l.count())
						assert.Equal(t, queue{delivered: 3}, queueOf(tg))
						assert.Empty(t, log.text())
						assert.Len(t, r.registrations(true), 1)
					} else {
						assert.Equal(t, 3, l.count())
						assert.Equal(t, queue{dropped: 3}, queueOf(tg))
						assert.Equal(t, expiredQueue(tg), log.text())
						assert.Empty(t, r.registrations(false))
					}
					w.letGo()
					shutdownNow(t, r)
				})
			})
		}
	}
}

// A delivery taken from the queue whose attempt has not begun to send is
// counted with the queue, once.
func TestReportOfAnExpiredKeyCountsADeliveryJustTaken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, _, _, l, log := expiringQueue(t)
		tg.mu.Lock()
		j := tg.take(0)
		tg.mu.Unlock()
		r.wg.Add(1)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		assert.Equal(t, expiredQueue(tg), log.text())
		r.attempt(tg, j)
		synctest.Wait()
		assert.Equal(t, expiredQueue(tg), log.text())
		assert.Equal(t, queue{dropped: 3}, queueOf(tg))
		assert.Equal(t, 3, l.count())
		shutdownNow(t, r)
	})
}

// Shutdown does not wait for the save on behalf of the deliveries of an
// expired key: past its context they are dropped as the others are.
func TestShutdownWhileAnExpiredKeyWaitsForAChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, tg, _, w, l, log := expiringQueue(t)
		changed := make(chan error, 1)
		go func() {
			_, err := r.IssueKey(context.Background(), KeyRequest{})
			changed <- err
		}()
		<-w.started
		time.Sleep(2 * time.Minute)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		stopped := make(chan error, 1)
		go func() { stopped <- r.Shutdown(ctx) }()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		assert.False(t, queueOf(tg).running, "the worker ended with the context")
		w.results <- nil
		require.NoError(t, <-changed)
		require.ErrorIs(t, <-stopped, context.DeadlineExceeded)
		assert.Equal(t, 3, l.count())
		assert.Equal(t, "relay: 3 deliveries to "+tg.host+" not sent before Shutdown ended were dropped\n", log.text())
	})
}
