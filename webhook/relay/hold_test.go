package relay

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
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

// Jobs taken just before the target was held go back to their places,
// whichever is returned first; a full queue drops the oldest.
func TestTakenJobsGoBackToTheirPlaces(t *testing.T) {
	for name, tt := range map[string]struct {
		queued  int
		want    []int // the first jobs of the queue, by number
		waiting int
		dropped uint64
	}{
		"room":         {queued: 2, want: []int{0, 1, 2, 3}, waiting: 4},
		"room for one": {queued: maxQueued - 1, want: []int{1, 2, 3}, waiting: maxQueued, dropped: 1},
		"full":         {queued: maxQueued, want: []int{2, 3}, waiting: maxQueued, dropped: 2},
	} {
		for _, order := range [][]int{{0, 1}, {1, 0}} {
			t.Run(fmt.Sprint(name, order), func(t *testing.T) {
				r, _, _, _ := heldKeyTarget(t, 1)
				var log errs
				r.onError = log.add
				sends := countDeliveries(r)
				tg := r.registrations(false)[0].target
				f := &forward{event: readEvent([]byte(stmt("jar", "x", 5)))}
				jobs := []*job{{fwd: f}, {fwd: f}}
				tg.push(jobs[0])
				tg.push(jobs[1])
				tg.waiting, tg.inFlight = nil, 2 // taken
				tg.hold()
				for range tt.queued {
					jobs = append(jobs, &job{fwd: f})
					tg.push(jobs[len(jobs)-1])
				}
				for _, n := range order {
					r.wg.Add(1)
					r.attempt(tg, jobs[n])
				}
				assert.Zero(t, sends.Load())
				assert.Zero(t, tg.inFlight)
				assert.Len(t, tg.waiting, tt.waiting)
				for i, n := range tt.want {
					assert.Same(t, jobs[n], tg.waiting[i], "place %d", i)
				}
				assert.Equal(t, tt.dropped, tg.dropped)
				want := strings.Repeat(queueFullError(tg).Error()+"\n", int(tt.dropped))
				assert.Equal(t, want, log.text())
			})
		}
	}
}

// The target is closed after the attempt asked whether it still gets the
// event: only its own flags can stop the send then.
func TestTakenJobOfAClosedTargetIsDropped(t *testing.T) {
	for name, removed := range map[string]bool{"removed": true, "paused": false} {
		t.Run(name, func(t *testing.T) {
			r, _, _, _ := heldKeyTarget(t, 1)
			sends := countDeliveries(r)
			tg := r.registrations(false)[0].target
			tg.push(&job{fwd: &forward{event: readEvent([]byte(stmt("jar", "x", 5)))}})
			j := tg.take(0)
			assert.Len(t, tg.close(removed, ""), 1, "it is counted with the queue")
			if !removed {
				tg.reopen() // the report cannot be taken back
			}
			r.wg.Add(1)
			r.attempt(tg, j)
			assert.Zero(t, sends.Load())
			assert.Zero(t, tg.inFlight)
			assert.Empty(t, tg.waiting)
			assert.EqualValues(t, 1, tg.dropped)
		})
	}
}

// A revocation that begins while a removal of the same target is being
// saved holds it on its own: the end of the removal does not release it.
func TestOverlappingHolds(t *testing.T) {
	for name, tt := range map[string]struct {
		removal error
		status  int
		left    int // targets, and events sent, once the revocation fails too
	}{
		"the removal is saved":     {nil, http.StatusNoContent, 0},
		"the removal is not saved": {errState, http.StatusInternalServerError, 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				sends := countDeliveries(r)
				path := pathTargets + "/" + r.Targets()[0].ID
				removed := make(chan int, 1)
				go func() { removed <- call(t, r.APIHandler(), http.MethodDelete, path, key, "").Code }()
				<-w.started
				revoked := make(chan error, 1)
				go func() { revoked <- r.RevokeKey(context.Background(), id) }()
				synctest.Wait()
				bankSends(t, r, "jar", "1")
				synctest.Wait()
				assert.Zero(t, sends.Load(), "both changes are being saved")
				w.results <- tt.removal
				assert.Equal(t, tt.status, <-removed)
				<-w.started
				synctest.Wait()
				assert.Zero(t, sends.Load(), "the revocation is being saved")
				w.results <- errState
				require.ErrorIs(t, <-revoked, errState)
				w.letGo()
				synctest.Wait()
				assert.EqualValues(t, tt.left, sends.Load())
				assert.Len(t, r.Targets(), tt.left)
				keys, err := r.Keys()
				require.NoError(t, err)
				assert.Len(t, keys, 1, "the key works again")
			})
		})
	}
}

// A retry that falls due during the hold is sent when it ends; one due
// later keeps its time.
func TestRetriesAroundAHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, id, w := heldKeyTarget(t, 1)
		l := &attemptLog{answer: func(_ context.Context, n int) outcome {
			if n <= 2 {
				return classify(http.StatusServiceUnavailable)
			}

			return ok200
		}}
		r.send = l.send
		start := time.Now()
		bankSends(t, r, "jar", "1") // its retry is due at 60 s
		<-w.started                 // the first failure is saved
		w.results <- nil
		time.Sleep(30 * time.Second)
		bankSends(t, r, "jar", "2") // its retry is due at 90 s
		time.Sleep(20 * time.Second)
		revoked := make(chan error, 1)
		go func() { revoked <- r.RevokeKey(context.Background(), id) }()
		<-w.started
		time.Sleep(20 * time.Second)
		synctest.Wait()
		assert.Equal(t, 2, l.count(), "no retry during the hold")
		w.results <- errState // at 70 s
		require.ErrorIs(t, <-revoked, errState)
		w.letGo()
		time.Sleep(time.Hour)
		synctest.Wait()
		var at []time.Duration
		for _, sent := range l.at {
			at = append(at, sent.Sub(start))
		}
		require.Equal(t, []time.Duration{0, 30 * time.Second, 70 * time.Second, 90 * time.Second}, at)
		assert.Same(t, l.forwards[0], l.forwards[2])
		assert.Same(t, l.forwards[1], l.forwards[3])
	})
}

// Once Shutdown was called a revocation is refused before it takes the
// key's access or holds its targets, also while another change is saved.
func TestRevocationAfterShutdownHoldsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, id, _ := heldKeyTarget(t, 1)
		require.NoError(t, r.Shutdown(context.Background()))
		r.api.changing <- struct{}{}
		revoked := make(chan error, 1)
		go func() { revoked <- r.RevokeKey(context.Background(), id) }()
		synctest.Wait()
		assert.Len(t, revoked, 1, "it does not wait for the change")
		assert.Zero(t, r.registrations(false)[0].target.holds)
		keys, err := r.Keys()
		require.NoError(t, err)
		assert.Len(t, keys, 1)
		<-r.api.changing
		require.ErrorIs(t, <-revoked, webhook.ErrShuttingDown)
	})
}

// A retry that the old address still has queued when another one is saved in
// its slot is dropped: the old one may have processed the event.
func TestReplacedSlotDropsItsRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		l := &attemptLog{answer: answerWith(classify(503))}
		r.send = l.send
		bankSends(t, r, "jar", "1")
		synctest.Wait()
		require.Equal(t, 1, r.Targets()[0].Queued, "a retry")
		rec := call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, []string{"tickets.example"}, l.hosts)
	})
}

// A revocation that waits for another change is saved by a third one before
// its own turn, or refused because of Shutdown.
func TestRevocationSettledBeforeItsOwnWrite(t *testing.T) {
	for _, end := range []string{"saved by another change", "Shutdown"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				sends := countDeliveries(r)
				pull := begin(r, http.MethodGet, pathNext+"?wait=25", key)
				issue := func() <-chan error {
					done := make(chan error, 1)
					go func() {
						_, err := r.IssueKey(context.Background(), KeyRequest{Name: "another"})
						done <- err
					}()

					return done
				}
				first := issue()
				<-w.started
				var second <-chan error
				if end != "Shutdown" {
					second = issue()
					synctest.Wait() // it is the next to write
				}
				revoked := make(chan error, 1)
				go func() { revoked <- r.RevokeKey(context.Background(), id) }()
				synctest.Wait()
				bankSends(t, r, "jar", "1")
				synctest.Wait()
				assert.Zero(t, sends.Load())
				assert.False(t, pull.returned())

				if end == "Shutdown" {
					stopped := make(chan error, 1)
					go func() { stopped <- r.Shutdown(context.Background()) }()
					synctest.Wait()
					w.results <- nil
					require.NoError(t, <-first)
					require.ErrorIs(t, <-revoked, webhook.ErrShuttingDown)
					require.NoError(t, <-stopped)
					assert.Equal(t, 1, w.count, "the revocation is not written")
					assert.EqualValues(t, 1, sends.Load(), "the event held meanwhile")
					keys, err := r.Keys()
					require.NoError(t, err)
					assert.Len(t, keys, 2, "the key is back")
					refusedPull(t, pull.rec, 503, "SHUTTING_DOWN", errShuttingDown.text)

					return
				}
				w.results <- nil
				require.NoError(t, <-first)
				<-w.started
				w.results <- nil
				require.NoError(t, <-second)
				require.NoError(t, <-revoked)
				assert.Equal(t, 2, w.count, "no write of its own")
				synctest.Wait()
				assert.Zero(t, sends.Load())
				assert.Empty(t, r.registrations(false))
				refusedPull(t, pull.rec, 403, "FORBIDDEN", "the credential is not accepted")
			})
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
				target := r.Targets()[0].ID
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
				want := "relay: events dropped from the queue of target " + target + ": 1 (the key was revoked or expired)\n"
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
// the events that came meanwhile: the next pull with it gets the first.
func TestPullWhoseWaitEndsDuringARevocation(t *testing.T) {
	for _, before := range []string{"no events before", "an event before"} {
		t.Run(before, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, nil)
				after := cursorOf(pullNow(t, r, key, ""))
				if before == "an event before" {
					bankSends(t, r, "jar", "0")
					after = cursorOf(pullNow(t, r, key, ""))
				}
				w := holdWrites(r)
				waiting := begin(r, http.MethodGet, pathNext+"?wait=2&after="+after, key)
				revoked := make(chan error, 1)
				go func() { revoked <- r.RevokeKey(context.Background(), id) }()
				<-w.started
				body := bankSends(t, r, "jar", "1")
				bankSends(t, r, "jar", "2")
				start := time.Now()
				<-waiting.done
				assert.Equal(t, 2*time.Second, time.Since(start))
				assert.Equal(t, http.StatusNoContent, waiting.rec.Code)
				assert.Equal(t, after, cursorOf(waiting.rec))
				w.results <- errState
				require.ErrorIs(t, <-revoked, errState)
				assert.Equal(t, body, pullNow(t, r, key, "after="+cursorOf(waiting.rec)).Body.String())
			})
		})
	}
}

// Events pushed out of the mailbox during the save are a gap that the
// program sees, also when its pull had no cursor.
func TestPullWithoutACursorSeesAGapAfterARevocation(t *testing.T) {
	for name, limit := range map[string]func(*mailboxes){
		"events": func(m *mailboxes) { m.maxEvents = 1 },
		"bytes":  func(m *mailboxes) { m.maxBytes = int64(len(stmt("jar", "1", 100))) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, nil)
				limit(r.api.mail)
				w := holdWrites(r)
				waiting := begin(r, http.MethodGet, pathNext+"?wait=2", key)
				revoked := make(chan error, 1)
				go func() { revoked <- r.RevokeKey(context.Background(), id) }()
				<-w.started
				bankSends(t, r, "jar", "1")
				second := bankSends(t, r, "jar", "2")
				<-waiting.done
				assert.Equal(t, http.StatusNoContent, waiting.rec.Code)
				empty, ok := parseCursor(cursorOf(waiting.rec))
				require.True(t, ok)
				assert.Zero(t, empty.seq)
				w.results <- errState
				require.ErrorIs(t, <-revoked, errState)
				next := pullNow(t, r, key, "after="+empty.String())
				assert.Equal(t, second, next.Body.String())
				assert.Equal(t, cursor{empty.epoch, 2}.String(), cursorOf(next), "1 is missing")
			})
		})
	}
}

// A pull that has its turn but has not looked at the mailbox when a
// revocation begins is refused like a new one.
func TestPullThatHasNotLookedIsRefusedDuringARevocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, nil)
		w := holdWrites(r)
		turn, _, aerr := r.beginPull(id)
		require.Nil(t, aerr)
		revoked := make(chan error, 1)
		go func() { revoked <- r.RevokeKey(context.Background(), id) }()
		<-w.started
		got, _ := r.api.pullStep(turn, cursor{})
		assert.Equal(t, pullGone, got.kind)
		turn.end()
		w.results <- errState
		require.ErrorIs(t, <-revoked, errState)
		assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "").Code, "the key works again")
	})
}

func TestPullWaitsOnAfterAFailedRevocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, nil)
		w := holdWrites(r)
		waiting := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		revoked := make(chan error, 1)
		go func() { revoked <- r.RevokeKey(context.Background(), id) }()
		<-w.started
		w.results <- errState
		require.ErrorIs(t, <-revoked, errState)
		assert.False(t, waiting.returned())
		body := bankSends(t, r, "jar", "1")
		<-waiting.done
		assert.Equal(t, body, waiting.rec.Body.String())
	})
}
