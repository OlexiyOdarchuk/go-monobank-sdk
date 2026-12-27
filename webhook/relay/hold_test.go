package relay

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func countDeliveries(r *Relay) *atomic.Int32 {
	var sends atomic.Int32
	r.send = func(context.Context, *target, *forward) outcome { sends.Add(1); return outcome{kind: delivered} }
	return &sends
}

func TestHoldDuringSave(t *testing.T) {
	for _, change := range []string{"revoke", "remove", "register then revoke"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				sends := countDeliveries(r)
				pull := begin(r, http.MethodGet, pathNext+"?wait=25", key)
				synctest.Wait()
				if change == "register then revoke" {
					go call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
					<-w.started
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					if change == "remove" {
						path := pathTargets + "/" + r.Targets()[0].ID
						assert.Equal(t, 500, call(t, r.APIHandler(), http.MethodDelete, path, key, "").Code)
					} else {
						assert.ErrorIs(t, r.RevokeKey(t.Context(), id), errState)
					}
				}()
				if change == "register then revoke" {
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
		body := bankSends(t, r, "jar", "1")
		synctest.Wait()
		assert.EqualValues(t, 1, sends.Load())
		assert.Equal(t, body, pullNow(t, r, key, "").Body.String())
	})
}
