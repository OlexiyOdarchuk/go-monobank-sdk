package relay

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// An attempt in flight when its target closes is not in the report of the
// queue. If it fails, and would have been tried again, it is a report of
// its own; if it succeeds nothing was lost.
func TestAttemptInFlightWhenItsTargetCloses(t *testing.T) {
	const refusal = "relay: an event was dropped for the target at tickets.example after 1 attempts: HTTP 404\n"
	for name, tt := range map[string]struct {
		change func(t *testing.T, r *Relay, key, id, target string)
		why    string
	}{
		"removed": {removeTarget, "the target was removed"},
		"paused":  {pauseTarget, "the target was paused"},
		"revoked": {revokeForTarget, "the key was revoked or expired"},
		"replaced": {func(t *testing.T, r *Relay, key, _, _ string) {
			call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
		}, "the target was removed"},
	} {
		for status, dropped := range map[int]uint64{200: 0, 503: 1, 404: 1} {
			t.Run(fmt.Sprint(name, " ", status), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r, key, id, w := heldKeyTarget(t, 1)
					w.letGo()
					var log errs
					r.onError = log.add
					r.send = func(context.Context, *target, *forward) outcome {
						time.Sleep(time.Second)

						return classify(status)
					}
					tg := r.registrations(false)[0].target
					bankSends(t, r, "jar", "1")
					synctest.Wait()
					tt.change(t, r, key, id, tg.id)
					synctest.Wait()
					assert.Empty(t, log.text(), "nothing was queued")
					time.Sleep(time.Hour)
					synctest.Wait()
					want := map[int]string{
						503: "relay: events lost in flight to target " + tg.id + ": 1 (" + tt.why + ")\n",
						404: refusal,
					}[status]
					assert.Equal(t, want, log.text())
					assert.Equal(t, queue{delivered: 1 - dropped, dropped: dropped}, queueOf(tg))
					shutdownNow(t, r)
				})
			})
		}
	}
}

// The retry of an attempt whose target was paused only for a moment, and
// is open again when it fails, goes on as usual.
func TestAttemptInFlightOfATargetPausedForAMoment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		var log errs
		r.onError = log.add
		sent := 0
		r.send = func(context.Context, *target, *forward) outcome {
			sent++
			time.Sleep(time.Second)
			if sent == 1 {
				return classify(503)
			}

			return ok200
		}
		tg := r.registrations(false)[0].target
		bankSends(t, r, "jar", "1")
		synctest.Wait()
		pauseTarget(t, r, key, "", tg.id)
		call(t, r.APIHandler(), http.MethodPatch, pathTargets+"/"+tg.id, key, `{"paused":false}`)
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Empty(t, log.text())
		assert.Equal(t, queue{delivered: 1}, queueOf(tg))
		shutdownNow(t, r)
	})
}

var lostCount = regexp.MustCompile(`^relay: events (?:dropped from the queue of|lost in flight to) target [a-z2-7]{16}: (\d+) \(`)

// seedVar is the environment variable that makes the next test choose as in
// a run that logged it.
const seedVar = "RELAY_TEST_SEED"

// Whatever happens to the targets, an event queued for one is delivered or
// reported as lost, and never both or twice.
func TestEveryQueuedEventIsDeliveredOrReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const events = 4000
		// Of the choices only: the scheduling is not repeatable.
		seed := rand.Uint64()
		if s := os.Getenv(seedVar); s != "" {
			var err error
			seed, err = strconv.ParseUint(s, 10, 64)
			require.NoError(t, err)
		}
		t.Logf("%s=%d", seedVar, seed)
		var mu sync.Mutex
		random := rand.New(rand.NewPCG(seed, 575))
		intN := func(n int) int {
			mu.Lock()
			defer mu.Unlock()

			return random.IntN(n)
		}
		r, _, id, _ := heldKeyTarget(t, 1)
		r.api.write = func(string, []byte) error { return nil }
		var log errs
		r.onError = log.add
		r.send = func(context.Context, *target, *forward) outcome {
			if intN(2) == 0 {
				time.Sleep(time.Duration(intN(20)) * time.Millisecond)
			}

			return classify([]int{200, 200, 503, 404}[intN(4)])
		}
		all := map[*target]bool{r.registrations(false)[0].target: true}
		change := func(edit func(g *registration)) {
			assert.NoError(t, r.api.changeTargets(context.Background(), func(gs []registration) ([]registration, error) {
				edit(&gs[0])

				return gs, nil
			}))
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := range 400 {
				if intN(2) == 0 {
					time.Sleep(time.Duration(intN(90)) * time.Second)
				} else {
					time.Sleep(time.Duration(intN(5)) * time.Millisecond)
				}
				switch i % 8 {
				case 0, 4:
					change(func(g *registration) { g.paused = true })
					change(func(g *registration) { g.paused = false })

					continue
				case 1, 5:
					change(func(g *registration) { g.filter = Filter{Direction: Debit} })
					time.Sleep(time.Duration(intN(61)) * time.Second)
					change(func(g *registration) { g.filter = Filter{} })

					continue
				case 2, 6:
					setScope(t, r, id, "other")
					time.Sleep(time.Duration(intN(61)) * time.Second)
					setScope(t, r, id, "jar")

					continue
				}
				next, aerr := r.api.newDynamicTarget(id, "https://next.example/")
				if !assert.Nil(t, aerr) {
					return
				}
				all[next] = true
				change(func(g *registration) { g.replaces, g.target = g.target, next })
			}
		}()
		queued := 0
		for i := range events {
			if i%8 == 0 {
				time.Sleep(time.Duration(intN(60)) * time.Second)
			}
			f := &forward{event: readEvent([]byte(stmt("jar", strconv.Itoa(i), 5)))}
			if r.enqueueAll(f, matchAnswers{}).taken {
				queued++
			}
		}
		<-done
		require.NoError(t, r.RevokeKey(context.Background(), id))
		time.Sleep(time.Hour)
		synctest.Wait()

		var delivered, dropped uint64
		for tg := range all {
			q := queueOf(tg)
			assert.Zero(t, q.waiting)
			delivered += q.delivered
			dropped += q.dropped
		}
		lost, byChange := 0, 0
		for _, err := range log.all {
			n := 1 // of an event the target refused
			if m := lostCount.FindStringSubmatch(err.Error()); m != nil {
				n, _ = strconv.Atoi(m[1])
				if strings.Contains(err.Error(), "no longer lets them through") {
					byChange++
				}
			} else {
				assert.Contains(t, err.Error(), "an event was dropped for the target at")
			}
			lost += n
		}
		assert.Positive(t, delivered)
		assert.Positive(t, byChange)
		t.Logf("queued %d, delivered %d, dropped %d, reports of changes %d", queued, delivered, dropped, byChange)
		assert.EqualValues(t, queued, delivered+dropped)
		assert.EqualValues(t, lost, dropped)
		shutdownNow(t, r)
	})
}

// OnError called for what an adoption dropped may use the relay, and adopt
// again.
func TestOnErrorOfAnAdoptionMayAdopt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := adminRelay(t)
		fakeTargets(t, r)
		r.send = (&attemptLog{answer: answerWith(classify(503))}).send
		b := &adoptionBank{url: adoptedURL}
		require.NoError(t, r.AdoptExisting(t.Context(), b))
		tg := r.registrations(false)[0].target
		pauseTarget(t, r, adminSecret, "", tg.id)

		// Adopting it again opens it; the bank refuses, so it is paused as
		// it was, with what came meanwhile.
		refusing := &refusingBank{adoptionBank: adoptionBank{url: adoptedURL}, meanwhile: func() {
			tg.mu.Lock()
			tg.push(&job{notBefore: time.Now().Add(time.Hour)})
			tg.mu.Unlock()
		}}
		calls := 0
		r.api.report = func(err error) {
			calls++
			assert.Equal(t, "relay: events dropped from the queue of target "+tg.id+": 1 (the target was paused)", err.Error())
			assert.Len(t, r.Targets(), 1)
			_, issued := r.IssueKey(t.Context(), KeyRequest{})
			assert.NoError(t, issued)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			assert.NoError(t, r.AdoptExisting(ctx, &adoptionBank{url: adoptedURL}))
		}
		require.Error(t, r.AdoptExisting(t.Context(), refusing))
		assert.Equal(t, 1, calls)
		shutdownNow(t, r)
	})
}

// refusingBank refuses the webhook, after meanwhile.
type refusingBank struct {
	adoptionBank
	meanwhile func()
}

func (b *refusingBank) SetWebHook(context.Context, string) error {
	b.meanwhile()

	return &monobank.APIError{StatusCode: http.StatusBadRequest}
}
