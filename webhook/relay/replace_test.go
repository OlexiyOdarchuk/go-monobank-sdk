package relay

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slowly is how long an address of a tryLog takes to answer.
const slowly = time.Second

var itemID = regexp.MustCompile(`"statementItem":\{"id":"([^"]*)"`)

// tryLog is what each host was sent, as the ids of the events. A host
// answers after slowly with its status, 200 without one.
type tryLog struct {
	mu       sync.Mutex
	status   map[string]int
	sent     map[string][]string
	forwards []*forward
}

func logTries(r *Relay, status map[string]int) *tryLog {
	l := &tryLog{status: status, sent: map[string][]string{}}
	r.send = func(ctx context.Context, t *target, f *forward) outcome {
		l.mu.Lock()
		l.sent[t.host] = append(l.sent[t.host], idOf(f))
		l.forwards = append(l.forwards, f)
		status := l.status[t.host]
		l.mu.Unlock()
		select {
		case <-time.After(slowly):
		case <-ctx.Done():
			return outcome{kind: retry, reason: "network error"}
		}
		if status == 0 {
			return ok200
		}

		return classify(status)
	}

	return l
}

func idOf(f *forward) string {
	if m := itemID.FindSubmatch(f.body); m != nil {
		return string(m[1])
	}

	return ""
}

func (l *tryLog) at(host string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.sent[host])
}

// waitingIDs are the events tg has queued, in order.
func waitingIDs(tg *target) []string {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	var out []string
	for _, j := range tg.waiting {
		out = append(out, idOf(j.fwd))
	}

	return out
}

func numbered(from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, strconv.Itoa(i))
	}

	return out
}

func sendNumbered(t *testing.T, r *Relay, from, to int) {
	t.Helper()
	for _, id := range numbered(from, to) {
		bankSends(t, r, "jar", id)
	}
	synctest.Wait()
}

// setHook registers https://<host>/ with the relay key and returns the
// status of the answer.
func setHook(t *testing.T, r *Relay, key, host, filter string) int {
	t.Helper()
	body := `{"webHookUrl":"https://` + host + `/"` + filter + `}`

	return call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, body).Code
}

func soleTarget(t *testing.T, r *Relay) *target {
	t.Helper()
	gs := r.registrations(false)
	require.Len(t, gs, 1)
	assert.Nil(t, gs[0].replaces, "kept for the change only")

	return gs[0].target
}

// What was never attempted moves to the new address in its order, before
// the events that come later. An event attempted once stays behind: a retry
// is dropped with the queue, and an attempt in progress has no next one.
func TestReplacedAddressMovesWhatWasNotAttempted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		var log errs
		r.onError = log.add
		l := logTries(r, map[string]int{"tickets.example": 503})
		old := soleTarget(t, r)
		old.mu.Lock()
		old.failingSince = time.Now() // so that the failures below are not saved
		old.mu.Unlock()
		sendNumbered(t, r, 0, 0)
		time.Sleep(2 * slowly) // 0 waits for its retry
		sendNumbered(t, r, 1, 8)

		status := make(chan int, 1)
		go func() { status <- setHook(t, r, key, "two.example", "") }()
		<-w.started
		sendNumbered(t, r, 9, 10)
		w.results <- nil
		require.Equal(t, http.StatusOK, <-status)
		w.letGo()
		sendNumbered(t, r, 11, 12)

		next := soleTarget(t, r)
		assert.ElementsMatch(t, numbered(0, 4), l.at("tickets.example"))
		assert.ElementsMatch(t, numbered(5, 8), l.at("two.example"))
		assert.Equal(t, numbered(9, 12), waitingIDs(next))
		is := r.Targets()[0]
		assert.Equal(t, 4, is.Queued)
		assert.Equal(t, 4, is.InFlight)
		gs := r.registrations(false)
		assert.Nil(t, gs[0].stored().FailingSince, "its health is its own")
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Len(t, l.at("tickets.example"), 5, "nothing more")
		assert.ElementsMatch(t, numbered(5, 12), l.at("two.example"))
		assert.Equal(t, queue{delivered: 8}, queueOf(next))
		assert.Equal(t, queue{dropped: 5}, queueOf(old), "what moved is not counted here")
		want := droppedFrom(old, "1 (the target was removed)\n") +
			strings.Repeat("relay: events lost in flight to target "+old.id+": 1 (the target was removed)\n", 4)
		assert.Equal(t, want, log.text())
		shutdownNow(t, r)
	})
}

// A moved delivery is the one that came, its counter of relays included,
// and has all three attempts at the new address.
func TestMovedDeliveryHasItsWholeSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		l := logTries(r, map[string]int{"two.example": 503})
		sendNumbered(t, r, 1, 4)
		d := delivery(t, stmt("jar", "5", 100), "2")
		require.NoError(t, r.Forward(t.Context(), d))
		require.Equal(t, http.StatusOK, setHook(t, r, key, "two.example", ""))
		for _, attempts := range []int{1, 2, 3, 3} {
			synctest.Wait()
			assert.Equal(t, slices.Repeat([]string{"5"}, attempts), l.at("two.example"))
			time.Sleep(retryDelays[min(attempts, 2)-1] + slowly)
		}
		for _, f := range l.forwards[4:] {
			assert.Equal(t, forward{readEvent(d.Body), d.Body, "c2lnbg==", "k1", 3}, *f)
		}
		shutdownNow(t, r)
	})
}

func TestReplacementThatFailsMovesNothing(t *testing.T) {
	for name, tt := range map[string]struct {
		host   string
		status int
	}{
		"not saved":           {"two.example", http.StatusInternalServerError},
		"the GET is refused":  {"two.example/bad?", http.StatusUnprocessableEntity},
		"a forbidden address": {"127.0.0.1", http.StatusUnprocessableEntity},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, _, _ := heldKeyTarget(t, 1)
				r.api.write = func(string, []byte) error { return errState }
				l := logTries(r, nil)
				old := soleTarget(t, r)
				sendNumbered(t, r, 1, 6)
				require.Equal(t, tt.status, setHook(t, r, key, tt.host, ""))
				assert.Same(t, old, soleTarget(t, r))
				assert.Equal(t, numbered(5, 6), waitingIDs(old))
				time.Sleep(time.Minute)
				synctest.Wait()
				assert.ElementsMatch(t, numbered(1, 6), l.at("tickets.example"))
				assert.Len(t, l.sent, 1)
				shutdownNow(t, r)
			})
		})
	}
}

// What the second address had no time to attempt goes on to the third.
func TestTwoReplacementsInARow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		var log errs
		r.onError = log.add
		l := logTries(r, nil)
		sendNumbered(t, r, 1, 14)
		require.Equal(t, http.StatusOK, setHook(t, r, key, "two.example", ""))
		synctest.Wait()
		require.Equal(t, http.StatusOK, setHook(t, r, key, "three.example", ""))
		synctest.Wait()
		assert.Equal(t, numbered(13, 14), waitingIDs(soleTarget(t, r)))
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.ElementsMatch(t, numbered(1, 4), l.at("tickets.example"))
		assert.ElementsMatch(t, numbered(5, 8), l.at("two.example"))
		assert.ElementsMatch(t, numbered(9, 14), l.at("three.example"))
		assert.Empty(t, log.text())
		shutdownNow(t, r)
	})
}

// The same address again keeps its queue, with the attempts made.
func TestTheSameAddressKeepsItsQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		l := logTries(r, map[string]int{"tickets.example": 503})
		old := soleTarget(t, r)
		sendNumbered(t, r, 1, 1)
		time.Sleep(2 * slowly)
		require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
		assert.Same(t, old, soleTarget(t, r))
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, []string{"1", "1", "1"}, l.at("tickets.example"))
		shutdownNow(t, r)
	})
}

// A moved event that the new filter, or the scope the key has now, does not
// let through is dropped, counted and reported as after a change of either.
func TestMovedEventsPassTheFilterAndTheScope(t *testing.T) {
	for name, tt := range map[string]struct {
		filter string
		before func(t *testing.T, r *Relay, id string)
		why    string
	}{
		"filter": {`,"filter":{"direction":"debit"}`, func(*testing.T, *Relay, string) {}, whyFilter},
		"scope": {"", func(t *testing.T, r *Relay, id string) {
			t.Helper()
			setScope(t, r, id, "other")
		}, whyScope},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				w.letGo()
				var log errs
				r.onError = log.add
				l := logTries(r, nil)
				old := soleTarget(t, r)
				sendNumbered(t, r, 1, 7)
				tt.before(t, r, id)
				require.Equal(t, http.StatusOK, setHook(t, r, key, "two.example", tt.filter))
				synctest.Wait()
				next := soleTarget(t, r)
				assert.Empty(t, l.at("two.example"))
				assert.Equal(t, queue{dropped: 3}, queueOf(next))
				assert.Equal(t, droppedFrom(next, "3 ("+tt.why+")\n"), log.text())
				time.Sleep(time.Minute)
				synctest.Wait()
				assert.Equal(t, queue{delivered: 4}, queueOf(old))
				shutdownNow(t, r)
			})
		})
	}
}

func TestMovedEventsThatPassTheFilterAreSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		var log errs
		r.onError = log.add
		l := logTries(r, nil)
		sendNumbered(t, r, 1, 5)
		require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "out", -1))))
		require.Equal(t, http.StatusOK, setHook(t, r, key, "two.example", `,"filter":{"direction":"debit"}`))
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Equal(t, []string{"out"}, l.at("two.example"))
		assert.Equal(t, droppedFrom(soleTarget(t, r), "1 (the target's filter no longer lets them through)\n"), log.text())
		shutdownNow(t, r)
	})
}

// Jobs the worker has taken but not begun to send move too, to their places,
// and the old address does not send them. Past the bound the oldest go.
func TestTakenJobsMoveWithinTheBound(t *testing.T) {
	for name, tt := range map[string]struct{ queued, lost int }{
		"room": {10, 0}, "the bound": {maxQueued - 2, 0}, "one over": {maxQueued - 1, 1}, "full": {maxQueued, 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _, _, w := heldKeyTarget(t, 1)
				w.letGo()
				var log errs
				r.onError = log.add
				l := logTries(r, nil)
				old := soleTarget(t, r)
				next, aerr := r.api.newDynamicTarget(ownerAdmin, "https://two.example/")
				require.Nil(t, aerr)
				old.mu.Lock()
				old.push(&job{fwd: numberedForward(1)})
				old.push(&job{fwd: numberedForward(2)})
				taken := []*job{old.take(0), old.take(0)}
				slices.Reverse(old.starting) // whichever was taken first
				for i := range tt.queued {
					old.push(&job{fwd: numberedForward(3 + i)})
				}
				old.mu.Unlock()

				// The old address has no worker, so the new one gets none and
				// the queue stays to be looked at.
				require.NoError(t, r.api.changeTargets(t.Context(), func(gs []registration) ([]registration, error) {
					gs[0].replaces, gs[0].target = old, next

					return gs, nil
				}))
				assert.Equal(t, numbered(1+tt.lost, 2+tt.queued), waitingIDs(next))
				assert.Equal(t, strings.Repeat(queueFullError(next).Error()+"\n", tt.lost), log.text())
				assert.Equal(t, queue{waiting: 2 + tt.queued - tt.lost, dropped: uint64(tt.lost)}, queueOf(next))

				r.wg.Add(2)
				for _, j := range taken {
					go r.attempt(old, j)
				}
				synctest.Wait()
				assert.Empty(t, l.at("tickets.example"))
				assert.Equal(t, queue{}, queueOf(old))
				assert.Zero(t, old.inFlight)
			})
		})
	}
}

func numberedForward(i int) *forward {
	body := []byte(stmt("jar", strconv.Itoa(i), 5))

	return &forward{event: readEvent(body), body: body}
}

// A replacement being saved when Shutdown starts still moves the queue. The
// new address has until the deadline; the rest is reported.
func TestShutdownWhileAnAddressIsReplaced(t *testing.T) {
	const lost = "relay: 2 deliveries to two.example not sent before Shutdown ended were dropped\n"
	for name, tt := range map[string]struct {
		savedAfter, deadline time.Duration
		first, second        []string // sent to each address
		report               string
		err                  error
	}{
		"in time": {slowly / 2, time.Minute, numbered(1, 4), numbered(5, 6), "", nil},
		// The attempts at the new address are cancelled.
		"the deadline passes": {slowly / 2, slowly * 5 / 4, numbered(1, 4), numbered(5, 6), lost, context.DeadlineExceeded},
		// The worker of the old address has ended by then, and none starts.
		"saved after the deadline": {slowly, slowly / 2, numbered(1, 4), nil, lost, context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, _, w := heldKeyTarget(t, 1)
				var log errs
				r.onError = log.add
				l := logTries(r, nil)
				sendNumbered(t, r, 1, 6)
				status := make(chan int, 1)
				go func() { status <- setHook(t, r, key, "two.example", "") }()
				<-w.started
				stopped := make(chan error, 1)
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), tt.deadline)
					defer cancel()
					stopped <- r.Shutdown(ctx)
				}()
				synctest.Wait()
				assert.Equal(t, http.StatusServiceUnavailable, setHook(t, r, key, "three.example", ""), "not begun yet")
				time.Sleep(tt.savedAfter)
				w.results <- nil
				require.Equal(t, http.StatusOK, <-status)
				require.ErrorIs(t, <-stopped, tt.err)
				assert.ElementsMatch(t, tt.first, l.at("tickets.example"))
				assert.ElementsMatch(t, tt.second, l.at("two.example"))
				// Attempts that the deadline cancelled are reports of their own.
				if tt.second == nil || tt.err == nil {
					text := log.text()
					if tt.report != "" {
						assert.Contains(t, text, tt.report)
					} else {
						assert.Empty(t, text)
					}
				}
				q := queueOf(soleTarget(t, r))
				assert.EqualValues(t, 2, q.delivered+q.dropped)
				assert.Zero(t, q.waiting)
				assert.False(t, q.running)
			})
		})
	}
}

// A revocation that begins while the new address is being saved holds what
// was moved: it is dropped with the key, or sent when the key comes back.
func TestRevocationWhileAnAddressIsReplaced(t *testing.T) {
	for name, result := range map[string]error{"saved": nil, "not saved": errState} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				var log errs
				r.onError = log.add
				l := logTries(r, nil)
				sendNumbered(t, r, 1, 6)
				go setHook(t, r, key, "two.example", "")
				<-w.started
				revoked := make(chan error, 1)
				go func() { revoked <- r.RevokeKey(context.Background(), id) }()
				synctest.Wait()
				w.results <- nil // the address
				<-w.started
				synctest.Wait()
				next := soleTarget(t, r)
				assert.Equal(t, numbered(5, 6), waitingIDs(next))
				time.Sleep(time.Minute)
				assert.Empty(t, l.at("two.example"), "held")
				w.results <- result
				require.ErrorIs(t, <-revoked, result)
				w.letGo()
				time.Sleep(time.Minute)
				synctest.Wait()
				if result == nil {
					assert.Empty(t, l.at("two.example"))
					assert.Equal(t, droppedFrom(next, "2 (the key was revoked or expired)\n"), log.text())
				} else {
					assert.ElementsMatch(t, numbered(5, 6), l.at("two.example"))
					assert.Empty(t, log.text())
				}
				shutdownNow(t, r)
			})
		})
	}
}

// When the write of the new address has saved the revocation of the key too,
// the queue is dropped with the key.
func TestNothingMovesForAKeyThatIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, id, w := heldKeyTarget(t, 1)
		w.letGo()
		var log errs
		r.onError = log.add
		l := logTries(r, nil)
		sendNumbered(t, r, 1, 6)
		old := soleTarget(t, r)
		next, aerr := r.api.newDynamicTarget(id, "https://two.example/")
		require.Nil(t, aerr)
		require.NoError(t, r.api.lockChanges(t.Context()))
		r.api.mu.Lock()
		delete(r.api.keys, id)
		r.api.publish([]registration{{target: next, owner: id, slot: true, replaces: old}}, map[*target]bool{next: true})
		r.api.mu.Unlock()
		r.api.unlockChanges()
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Empty(t, r.registrations(false))
		assert.Empty(t, l.at("two.example"))
		assert.Equal(t, droppedFrom(old, "2 (the target was removed)\n"), log.text())
		shutdownNow(t, r)
	})
}

// Nothing moves from a paused address, which has no queue, and the new one
// is not paused.
func TestReplacingAPausedAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		l := logTries(r, nil)
		sendNumbered(t, r, 1, 6)
		pauseTarget(t, r, key, "", soleTarget(t, r).id)
		require.Equal(t, http.StatusOK, setHook(t, r, key, "two.example", ""))
		sendNumbered(t, r, 7, 7)
		time.Sleep(time.Minute)
		assert.Equal(t, []string{"7"}, l.at("two.example"))
		shutdownNow(t, r)
	})
}

// Only another address in a slot that has one moves a queue: an address
// emptied and then set is a removal and a new target.
func TestAnEmptiedSlotMovesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		l := logTries(r, nil)
		sendNumbered(t, r, 1, 6)
		call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":""}`)
		require.Equal(t, http.StatusOK, setHook(t, r, key, "two.example", ""))
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Empty(t, l.at("two.example"))
		shutdownNow(t, r)
	})
}

// A target added beside others leaves their queues alone: in another slot,
// without one, adopted, or of another owner with the same address.
func TestAnAddedTargetMovesNothing(t *testing.T) {
	for name, add := range map[string]func(t *testing.T, r *Relay, key string){
		"another slot": func(t *testing.T, r *Relay, key string) {
			t.Helper()
			require.Equal(t, http.StatusOK, setHook(t, r, key, "two.example", ""))
		},
		"no slot": func(t *testing.T, r *Relay, _ string) {
			t.Helper()
			rec := call(t, r.APIHandler(), http.MethodPost, pathTargets, adminSecret, `{"url":"https://two.example/"}`)
			require.Equal(t, http.StatusOK, rec.Code)
		},
		"adopted": func(t *testing.T, r *Relay, _ string) {
			t.Helper()
			require.NoError(t, r.AdoptExisting(t.Context(), &adoptionBank{url: "https://two.example/"}))
		},
		"another owner": func(t *testing.T, r *Relay, _ string) {
			t.Helper()
			require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, adminSecret, hookBody).Code)
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, _, w := heldKeyTarget(t, 2)
				w.letGo()
				l := logTries(r, nil)
				old := soleTarget(t, r)
				sendNumbered(t, r, 1, 6)
				add(t, r, key)
				gs := r.registrations(false)
				require.Len(t, gs, 2)
				assert.Equal(t, numbered(5, 6), waitingIDs(old))
				assert.Equal(t, queue{}, queueOf(gs[1].target))
				time.Sleep(time.Minute)
				synctest.Wait()
				assert.ElementsMatch(t, numbered(1, 6), l.at("tickets.example"))
				assert.Empty(t, l.at("two.example"))
				shutdownNow(t, r)
			})
		})
	}
}

// However often the address changes while events arrive, each accepted event
// is attempted, and at one address only: it is never a first attempt twice.
func TestEveryEventIsAttemptedAtOneAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const senders, events, changes = 4, 1000, 400
		r, _, id, w := heldKeyTarget(t, 1)
		w.letGo()
		r.api.write = func(string, []byte) error {
			time.Sleep(time.Duration(rand.IntN(3)) * time.Millisecond)
			if rand.IntN(4) == 0 {
				return errState
			}

			return nil
		}
		var mu sync.Mutex
		where := map[string]map[string]int{} // attempts by event and target
		r.send = func(_ context.Context, tg *target, f *forward) outcome {
			mu.Lock()
			by := where[idOf(f)]
			if by == nil {
				by = map[string]int{}
				where[idOf(f)] = by
			}
			by[tg.id]++
			mu.Unlock()
			time.Sleep(time.Duration(rand.IntN(4)) * time.Millisecond)

			return classify([]int{200, 200, 503, 404}[rand.IntN(4)])
		}
		var wg sync.WaitGroup
		for s := range senders {
			wg.Go(func() {
				for i := range events {
					bankSends(t, r, "jar", fmt.Sprint(s, "-", i))
					if rand.IntN(3) != 0 {
						time.Sleep(time.Duration(rand.IntN(6)) * time.Millisecond)
					}
				}
			})
		}
		saved := 0
		for i := range changes {
			next, aerr := r.api.newDynamicTarget(id, "https://next.example/"+strconv.Itoa(i))
			require.Nil(t, aerr)
			if r.api.changeTargets(context.Background(), func(gs []registration) ([]registration, error) {
				gs[0].replaces, gs[0].target = gs[0].target, next

				return gs, nil
			}) == nil {
				saved++
			}
			time.Sleep(time.Duration(rand.IntN(4)) * time.Millisecond)
		}
		wg.Wait()
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Positive(t, saved)
		assert.Len(t, where, senders*events)
		for id, by := range where {
			if len(by) != 1 {
				t.Errorf("event %s was attempted at %d addresses", id, len(by))
			}
		}
		shutdownNow(t, r)
	})
}
