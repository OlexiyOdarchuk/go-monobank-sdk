package relay

import (
	"context"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func countDeliveries(r *Relay) *atomic.Int32 {
	var sends atomic.Int32
	r.send = func(context.Context, *target, *forward) outcome { sends.Add(1); return outcome{kind: delivered} }
	return &sends
}

func TestHoldDuringSave(t *testing.T) {
	for _, change := range []string{"revoke", "remove", "register then revoke", "edit then revoke"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				sends := countDeliveries(r)
				pull := begin(r, http.MethodGet, pathNext+"?wait=25", key)
				synctest.Wait()
				path := pathTargets + "/" + r.Targets()[0].ID
				switch change {
				case "register then revoke":
					go call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
					<-w.started
				case "edit then revoke":
					go call(t, r.APIHandler(), http.MethodPatch, path, key, `{"paused":false}`)
					<-w.started
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					if change == "remove" {
						assert.Equal(t, 500, call(t, r.APIHandler(), http.MethodDelete, path, key, "").Code)
					} else {
						assert.ErrorIs(t, r.RevokeKey(t.Context(), id), errState)
					}
				}()
				if change == "register then revoke" || change == "edit then revoke" {
					synctest.Wait()
					w.results <- nil
				}
				<-w.started
				body := bankSends(t, r, "jar", "1")
				synctest.Wait()
				assert.Zero(t, sends.Load())
				if change != "remove" {
					assert.False(t, pull.returned())
				}
				w.results <- errState
				<-done
				w.letGo()
				synctest.Wait()
				assert.EqualValues(t, 1, sends.Load())
				<-pull.done
				assert.Equal(t, body, pull.rec.Body.String())
				assert.Equal(t, 204, pullNow(t, r, key, "after="+cursorOf(pull.rec)).Code)
			})
		})
	}
}

func TestHoldSurvivesTakenJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, id, w := heldKeyTarget(t, 1)
		sends := countDeliveries(r)
		target := r.api.targets[0].target
		target.inFlight = 1
		target.running = true
		r.wg.Add(2)
		go func() { _ = r.RevokeKey(t.Context(), id) }()
		<-w.started
		f := &forward{event: readEvent([]byte(stmt("jar", "x", 5)))}
		go r.run(target)
		go r.attempt(target, &job{fwd: f})
		synctest.Wait()
		assert.Zero(t, sends.Load())
		w.results <- errState
		w.letGo()
		synctest.Wait()
		assert.EqualValues(t, 1, sends.Load())
	})
}

func TestHoldReleasedOnPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, id, _ := heldKeyTarget(t, 1)
		sends := countDeliveries(r)
		pullNow(t, r, key, "")
		r.api.write = func(string, []byte) error { panic("store") }
		require.Panics(t, func() { _ = r.RevokeKey(t.Context(), id) })
		r.api.write = func(string, []byte) error { return nil }
		keys, err := r.Keys()
		require.NoError(t, err)
		require.Len(t, keys, 1, "the key works again")
		body := bankSends(t, r, "jar", "1")
		synctest.Wait()
		assert.EqualValues(t, 1, sends.Load())
		assert.Equal(t, body, pullNow(t, r, key, "").Body.String())
	})
}

func TestRemovalHoldReleasedOnPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, _ := heldKeyTarget(t, 1)
		sends := countDeliveries(r)
		path := pathTargets + "/" + r.Targets()[0].ID
		r.api.write = func(string, []byte) error {
			bankSends(t, r, "jar", "1")
			synctest.Wait()
			assert.Zero(t, sends.Load())
			panic("store")
		}
		require.Panics(t, func() { call(t, r.APIHandler(), http.MethodDelete, path, key, "") })
		synctest.Wait()
		assert.EqualValues(t, 1, sends.Load(), "the event queued during the save")
		assert.Len(t, r.Targets(), 1)
	})
}

// Once a removal is saved nothing more is sent to the target, whatever it
// had queued, and none of its goroutines is left.
func TestNothingIsSentAfterASavedRemoval(t *testing.T) {
	for _, change := range []string{"revoke", "remove"} {
		for _, state := range []string{"idle", "holding an event", "waiting for a retry"} {
			t.Run(change+" "+state, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r, key, id, w := heldKeyTarget(t, 1)
					l := &attemptLog{answer: answerWith(classify(503))}
					r.send = l.send
					tg := r.registrations(false)[0].target
					sent := 0
					if state == "waiting for a retry" {
						bankSends(t, r, "jar", "0")
						// The first failure is saved.
						<-w.started
						w.results <- nil
						synctest.Wait()
						sent = 1
						assert.Equal(t, 1, r.Targets()[0].Queued)
					}
					done := make(chan struct{})
					go func() {
						defer close(done)
						if change == "remove" {
							path := pathTargets + "/" + tg.id
							assert.Equal(t, 204, call(t, r.APIHandler(), http.MethodDelete, path, key, "").Code)
						} else {
							assert.NoError(t, r.RevokeKey(t.Context(), id))
						}
					}()
					<-w.started
					if state == "holding an event" {
						bankSends(t, r, "jar", "1")
					}
					w.results <- nil
					<-done
					w.letGo()

					ended := func(when string) {
						t.Helper()
						synctest.Wait()
						tg.mu.Lock()
						defer tg.mu.Unlock()
						assert.False(t, tg.running, when)
						assert.Empty(t, tg.waiting, when)
					}
					ended("after the save")
					tg.release()
					r.enqueue(tg, &job{fwd: &forward{}})
					ended("after a late release and a late event")
					bankSends(t, r, "jar", "2")
					time.Sleep(time.Hour)
					synctest.Wait()
					assert.Equal(t, sent, l.count())
					start := time.Now()
					require.NoError(t, r.Shutdown(context.Background()))
					assert.Zero(t, time.Since(start), "nothing to wait for")
				})
			})
		}
	}
}

// Until another URL is saved in a slot, the old one gets the events.
func TestReplacedSlotIsNotHeld(t *testing.T) {
	for name, tt := range map[string]struct {
		result error
		status int
		hosts  []string
	}{
		"saved":     {nil, 200, []string{"tickets.example", "two.example"}},
		"not saved": {errState, 500, []string{"tickets.example", "tickets.example"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, _, w := heldKeyTarget(t, 1)
				l := &attemptLog{answer: answerWith(ok200)}
				r.send = l.send
				done := make(chan struct{})
				go func() {
					defer close(done)
					rec := call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
					assert.Equal(t, tt.status, rec.Code)
				}()
				<-w.started
				bankSends(t, r, "jar", "1")
				synctest.Wait()
				assert.Equal(t, tt.hosts[:1], l.hosts, "sent during the save")
				w.results <- tt.result
				<-done
				bankSends(t, r, "jar", "2")
				synctest.Wait()
				assert.Equal(t, tt.hosts, l.hosts)
			})
		})
	}
}

func TestHoldDuringRemovalAfterFailureTTL(t *testing.T) {
	for name, result := range map[string]error{"saved": nil, "not saved": errState} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _, status := failingTarget(t)
				w := holdWrites(r)
				l := &attemptLog{answer: func(context.Context, int) outcome { return *status }}
				r.send = l.send
				time.Sleep(25 * time.Hour)
				bankSends(t, r, "jar", "2")
				<-w.started
				bankSends(t, r, "jar", "3")
				synctest.Wait()
				assert.Equal(t, 1, l.count(), "nothing is sent during the save")
				*status = ok200
				w.results <- result
				w.letGo()
				synctest.Wait()
				if result == nil {
					assert.Equal(t, 1, l.count())
					assert.Empty(t, r.Targets())

					return
				}
				assert.Equal(t, 2, l.count())
				assert.Len(t, r.Targets(), 1)
			})
		})
	}
}

// A job taken just before the target was held or closed.
func TestTakenJobIsPutBackOrDropped(t *testing.T) {
	for name, tt := range map[string]struct {
		queued  int
		close   bool
		waiting int
		first   bool // the job is the first in the queue
		dropped uint64
	}{
		"room in the queue": {queued: 2, waiting: 3, first: true},
		"full queue":        {queued: maxQueued, waiting: maxQueued, dropped: 1},
		"closed":            {close: true, dropped: 1},
	} {
		t.Run(name, func(t *testing.T) {
			r, _, _, _ := heldKeyTarget(t, 1)
			var log errs
			r.onError = log.add
			sends := countDeliveries(r)
			f := &forward{event: readEvent([]byte(stmt("jar", "x", 5)))}
			tg := r.registrations(false)[0].target
			if tt.close {
				tg.close(true)
			} else {
				tg.hold()
			}
			for range tt.queued {
				tg.waiting = append(tg.waiting, &job{fwd: f})
			}
			tg.inFlight = 1
			taken := &job{fwd: f}
			r.wg.Add(1)
			r.attempt(tg, taken)
			assert.Zero(t, sends.Load())
			assert.Zero(t, tg.inFlight)
			assert.Len(t, tg.waiting, tt.waiting)
			if len(tg.waiting) > 0 {
				assert.Equal(t, tt.first, tg.waiting[0] == taken)
			}
			assert.Equal(t, tt.dropped, tg.dropped)
			want := ""
			if tt.queued == maxQueued {
				want = queueFullError(tg).Error() + "\n"
			}
			assert.Equal(t, want, log.text())
		})
	}
}

func TestShutdownWhileHeld(t *testing.T) {
	for name, result := range map[string]error{"saved": nil, "not saved": errState} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _, id, w := heldKeyTarget(t, 1)
				var log errs
				r.onError = log.add
				sends := countDeliveries(r)
				revoked := make(chan error, 1)
				go func() { revoked <- r.RevokeKey(context.Background(), id) }()
				<-w.started
				bankSends(t, r, "jar", "1")
				stopped := make(chan error, 1)
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					stopped <- r.Shutdown(ctx)
				}()
				time.Sleep(time.Minute)
				synctest.Wait()
				assert.Empty(t, stopped, "it waits for the save, even past its deadline")
				w.results <- result
				require.ErrorIs(t, <-revoked, result)
				require.ErrorIs(t, <-stopped, context.DeadlineExceeded)
				assert.Zero(t, sends.Load())
				want := ""
				if result != nil {
					want = "relay: 1 deliveries to tickets.example not sent before Shutdown ended were dropped\n"
				}
				assert.Equal(t, want, log.text())
			})
		})
	}
}

// A pull that waits when a revocation begins gets nothing during the save;
// how it ends depends on the save. A new one is refused at once.
func TestPullDuringARevocation(t *testing.T) {
	for _, save := range []string{"saved", "not saved", "panic"} {
		t.Run(save, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, nil)
				started, finish := make(chan struct{}), make(chan struct{})
				r.api.write = func(string, []byte) error {
					close(started)
					<-finish
					switch save {
					case "panic":
						panic("store")
					case "not saved":
						return errState
					}

					return nil
				}
				waiting := begin(r, http.MethodGet, pathNext+"?wait=25", key)
				ended := make(chan struct{})
				go func() {
					defer close(ended)
					defer func() { assert.Equal(t, save == "panic", recover() != nil) }()
					_ = r.RevokeKey(context.Background(), id)
				}()
				<-started
				body := bankSends(t, r, "jar", "1")
				start := time.Now()
				refusedPull(t, pullNow(t, r, key, "wait=25"), 403, "FORBIDDEN", "the credential is not accepted")
				assert.Zero(t, time.Since(start), "a new pull does not wait")
				time.Sleep(time.Second)
				assert.False(t, waiting.returned())
				close(finish)
				<-ended
				<-waiting.done
				assert.Equal(t, time.Second, time.Since(start), "not at the end of its wait")
				if save == "saved" {
					refusedPull(t, waiting.rec, 403, "FORBIDDEN", "the credential is not accepted")

					return
				}
				assert.Equal(t, http.StatusOK, waiting.rec.Code)
				assert.Equal(t, body, waiting.rec.Body.String())
			})
		})
	}
}

// The cursor of a pull whose wait ends during the save acknowledges none of
// the events held meanwhile.
func TestPullWhoseWaitEndsDuringARevocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, nil)
		pullNow(t, r, key, "")
		bankSends(t, r, "jar", "1")
		first := cursorOf(pullNow(t, r, key, ""))
		w := holdWrites(r)
		waiting := begin(r, http.MethodGet, pathNext+"?wait=2&after="+first, key)
		revoked := make(chan error, 1)
		go func() { revoked <- r.RevokeKey(context.Background(), id) }()
		<-w.started
		body := bankSends(t, r, "jar", "2")
		bankSends(t, r, "jar", "3")
		start := time.Now()
		<-waiting.done
		assert.Equal(t, 2*time.Second, time.Since(start))
		assert.Equal(t, http.StatusNoContent, waiting.rec.Code)
		assert.Equal(t, first, cursorOf(waiting.rec))
		w.results <- errState
		require.ErrorIs(t, <-revoked, errState)
		assert.Equal(t, body, pullNow(t, r, key, "after="+cursorOf(waiting.rec)).Body.String())
	})
}
