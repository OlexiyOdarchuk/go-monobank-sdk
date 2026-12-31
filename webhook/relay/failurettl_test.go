package relay

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sendTo gives the relay the event id and waits until no attempt runs.
func sendTo(t *testing.T, r *Relay, id string) {
	t.Helper()
	require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", id, 1))))
	synctest.Wait()
}

// failingRelay has one target of a key that refuses every event.
func failingRelay(t *testing.T) (r *Relay, key string, status *outcome) {
	t.Helper()
	r, key, _, w := heldKeyTarget(t, 1)
	w.letGo()
	status = &outcome{kind: refused, reason: "HTTP 400"}
	r.send = func(context.Context, *target, *forward) outcome { return *status }

	return r, key, status
}

func TestTargetIsRemovedAfterThreeLostEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, _ := failingRelay(t)
		sendTo(t, r, "1")
		time.Sleep(25 * time.Hour)
		sendTo(t, r, "2")
		require.Len(t, r.Targets(), 1, "two events")
		sendTo(t, r, "3")
		assert.Empty(t, r.Targets())
	})
}

func TestTargetIsNotRemovedBeforeFailureTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, _ := failingRelay(t)
		for _, id := range []string{"1", "2", "3", "4"} {
			sendTo(t, r, id)
		}
		time.Sleep(24 * time.Hour)
		sendTo(t, r, "5")
		require.Len(t, r.Targets(), 1, "not more than FailureTTL")
		time.Sleep(time.Second)
		sendTo(t, r, "6")
		assert.Empty(t, r.Targets())
	})
}

// The attempts of one event are one event, and an event that is still to be
// tried again is not lost.
func TestAttemptsOfOneEventCountOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, status := failingRelay(t)
		*status = outcome{kind: retry, reason: "HTTP 503"}
		sendTo(t, r, "1")
		time.Sleep(25 * time.Hour)
		sendTo(t, r, "2")
		time.Sleep(time.Hour)
		require.Len(t, r.Targets(), 1, "six attempts of two events")
		for _, id := range []string{"3", "4", "5"} {
			sendTo(t, r, id)
		}
		time.Sleep(10 * time.Minute)
		require.Len(t, r.Targets(), 1, "their last attempts are to come")
		time.Sleep(2 * time.Minute)
		assert.Empty(t, r.Targets())
	})
}

func TestSuccessStartsTheCountOfLostEventsAnew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, status := failingRelay(t)
		sendTo(t, r, "1")
		sendTo(t, r, "2")
		*status = ok200
		sendTo(t, r, "3")
		*status = outcome{kind: refused, reason: "HTTP 400"}
		sendTo(t, r, "4")
		time.Sleep(25 * time.Hour)
		sendTo(t, r, "5")
		require.Len(t, r.Targets(), 1)
		sendTo(t, r, "6")
		assert.Empty(t, r.Targets())
	})
}

func TestUnpausingStartsTheCountOfLostEventsAnew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _ := failingRelay(t)
		sendTo(t, r, "1")
		sendTo(t, r, "2")
		path := pathTargets + "/" + r.Targets()[0].ID
		for _, body := range []string{`{"paused":true}`, `{"paused":false}`} {
			require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, path, key, body).Code)
		}
		sendTo(t, r, "3")
		time.Sleep(25 * time.Hour)
		sendTo(t, r, "4")
		require.Len(t, r.Targets(), 1)
		sendTo(t, r, "5")
		assert.Empty(t, r.Targets())
	})
}

// The state file says that the target fails since long ago, not how many
// events it lost.
func TestRestartStartsTheCountOfLostEventsAnew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, status := failingRelay(t)
		for _, id := range []string{"1", "2", "3"} {
			sendTo(t, r, id)
		}
		since := savedTargets(t, r)[0].FailingSince
		require.NotNil(t, since)
		time.Sleep(25 * time.Hour)

		crash(r)
		next := newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: r.api.stateFile})
		next.send = func(context.Context, *target, *forward) outcome { return *status }
		sendTo(t, next, "4")
		sendTo(t, next, "5")
		require.Len(t, next.Targets(), 1)
		assert.Equal(t, *since, *savedTargets(t, next)[0].FailingSince)
		sendTo(t, next, "6")
		assert.Empty(t, next.Targets())
	})
}

// The bank's repeats of an event are not queued again, so they are one lost
// event too, with an id or without one.
func TestRepeatsOfOneEventCountOnce(t *testing.T) {
	for name, id := range map[string]string{"by id": "1", "by body": ""} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _, _ := failingRelay(t)
				body := stmt("jar", id, 1)
				for _, wait := range []time.Duration{0, time.Minute, 10 * time.Minute, 25 * time.Hour} {
					time.Sleep(wait)
					require.NoError(t, r.Forward(t.Context(), delivery(t, body)))
					synctest.Wait()
				}
				sendTo(t, r, "2")
				require.Len(t, r.Targets(), 1, "two events")
				sendTo(t, r, "3")
				assert.Empty(t, r.Targets())
			})
		})
	}
}

// heldAttempt is a target that has failed for more than FailureTTL and lost
// lost events, with one more attempt on its way until end is called.
func heldAttempt(t *testing.T, lost int) (r *Relay, key string, end func()) {
	t.Helper()
	r, key, status := failingRelay(t)
	for i := range lost {
		sendTo(t, r, "lost "+strconv.Itoa(i))
	}
	time.Sleep(25 * time.Hour)
	held := make(chan struct{})
	r.send = func(context.Context, *target, *forward) outcome { <-held; return *status }
	sendTo(t, r, "held")

	return r, key, func() { close(held); synctest.Wait() }
}

func setPaused(t *testing.T, r *Relay, key, paused string) {
	t.Helper()
	path := pathTargets + "/" + r.Targets()[0].ID
	require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, path, key, `{"paused":`+paused+`}`).Code)
}

// An attempt that fails after its target was paused does not remove it, and
// says nothing about its health.
func TestAttemptThatEndsAfterAPauseDoesNotCount(t *testing.T) {
	for _, lost := range []int{0, 2, 3} {
		synctest.Test(t, func(t *testing.T) {
			r, key, end := heldAttempt(t, lost)
			g := r.api.targets[0].target
			since := g.failingSince
			setPaused(t, r, key, "true")
			end()
			require.Len(t, r.Targets(), 1)
			assert.Equal(t, since, g.failingSince)
			assert.Equal(t, lost, g.lost)
			assert.Equal(t, uint64(lost+1), r.Targets()[0].Dropped)

			setPaused(t, r, key, "false")
			r.send = func(context.Context, *target, *forward) outcome { return outcome{kind: refused, reason: "HTTP 400"} }
			sendTo(t, r, "1")
			sendTo(t, r, "2")
			sendTo(t, r, "3")
			time.Sleep(24 * time.Hour)
			require.Len(t, r.Targets(), 1, "the count began anew")
			time.Sleep(time.Second)
			sendTo(t, r, "4")
			assert.Empty(t, r.Targets())
		})
	}
}

// A delivery that succeeds after the pause does say something.
func TestSuccessAfterAPauseCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, status := failingRelay(t)
		sendTo(t, r, "1")
		held := make(chan struct{})
		r.send = func(context.Context, *target, *forward) outcome { <-held; return *status }
		sendTo(t, r, "2")
		setPaused(t, r, key, "true")
		*status = ok200
		close(held)
		synctest.Wait()
		g := r.api.targets[0].target
		assert.Equal(t, time.Now(), g.lastSuccess)
		assert.Zero(t, g.failingSince)
		assert.Zero(t, g.lost)
	})
}

// The pause may be saved while the removal waits for its turn.
func TestTargetPausedJustBeforeItsRemovalStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, end := heldAttempt(t, 2)
		w := holdWrites(r)
		go setPaused(t, r, key, "true")
		synctest.Wait() // the pause is being saved
		end()           // the third lost event: the removal waits for the save
		w.letGo()
		synctest.Wait()
		require.Len(t, r.Targets(), 1)
		assert.True(t, r.api.targets[0].paused)
	})
}

// Nor does an attempt count that began before a pause and fails after it
// ended. One that delivers its event does.
func TestAttemptFromBeforeAPauseDoesNotCountAfterIt(t *testing.T) {
	for _, status := range []outcome{{kind: refused, reason: "HTTP 400"}, ok200} {
		synctest.Test(t, func(t *testing.T) {
			r, key, now := failingRelay(t)
			held := make(chan struct{})
			r.send = func(context.Context, *target, *forward) outcome { <-held; return *now }
			sendTo(t, r, "held")
			setPaused(t, r, key, "true")
			setPaused(t, r, key, "false")
			*now = status
			close(held)
			synctest.Wait()
			g := r.api.targets[0].target
			assert.Zero(t, g.failingSince)
			assert.Zero(t, g.lost)
			assert.Equal(t, status.kind == delivered, !g.lastSuccess.IsZero())

			*now = outcome{kind: refused, reason: "HTTP 400"}
			sendTo(t, r, "after")
			assert.Equal(t, time.Now(), g.failingSince)
			assert.Equal(t, 1, g.lost)
		})
	}
}
