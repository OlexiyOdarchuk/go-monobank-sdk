package relay

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// changingRecord is an Options.Record during whose first Has something
// changes: Forward has chosen who needs the event, but not queued it.
type changingRecord struct {
	change func()
	added  []string
}

func (c *changingRecord) Has(context.Context, string) (bool, error) {
	if change := c.change; change != nil {
		c.change = nil
		change()
	}

	return false, nil
}

func (c *changingRecord) Add(_ context.Context, key string) error {
	c.added = append(c.added, key)

	return nil
}

// Who gets an event is decided when it is queued. An event nobody needs by
// then is not recorded, so a later delivery of it still gets through.
func TestTargetsChangeWhileForwardWaits(t *testing.T) {
	const two = `{"webHookUrl":"https://two.example/"}`
	for name, tt := range map[string]struct {
		method, path, token, body string
		hosts                     []string // who gets the event
	}{
		"another URL": {http.MethodPost, pathWebhook, "", two, []string{"two.example"}},
		"removed":     {http.MethodDelete, pathTargets + "/", "", "", nil},
		"cleared":     {http.MethodPost, pathWebhook, "", `{"webHookUrl":""}`, nil},
		"paused":      {http.MethodPatch, pathTargets + "/", "", `{"paused":true}`, nil},
		"narrowed":    {http.MethodPatch, pathTargets + "/", "", `{"filter":{"direction":"debit"}}`, nil},
		"revoked":     {http.MethodDelete, "/relay/v1/keys/", adminSecret, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				w.letGo()
				l := &attemptLog{answer: answerWith(ok200)}
				r.send = l.send
				path, token := tt.path, key
				switch path {
				case pathTargets + "/":
					path += r.Targets()[0].ID
				case "/relay/v1/keys/":
					path += id
				}
				if tt.token != "" {
					token = tt.token
				}
				record := &changingRecord{change: func() {
					require.Less(t, call(t, r.APIHandler(), tt.method, path, token, tt.body).Code, 300)
				}}
				r.record = record
				body := bankSends(t, r, "jar", "1")
				synctest.Wait()
				assert.Equal(t, tt.hosts, l.hosts)
				assert.Len(t, record.added, len(tt.hosts))

				require.Equal(t, http.StatusOK,
					call(t, r.APIHandler(), http.MethodPost, pathTargets, adminSecret, `{"url":"https://later.example/"}`).Code)
				require.NoError(t, r.Forward(context.Background(), delivery(t, body)))
				synctest.Wait()
				if tt.hosts == nil {
					assert.Equal(t, []string{"later.example"}, l.hosts)
				} else {
					assert.Equal(t, tt.hosts, l.hosts, "relayed once")
				}
			})
		})
	}
}

// A mailbox that is gone when the event is queued has not taken it.
func TestMailboxGoneWhileForwardWaits(t *testing.T) {
	for _, change := range []string{"revoked", "idle"} {
		t.Run(change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id := pullRelay(t, APIOptions{}, nil)
				pullNow(t, r, key, "")
				record := &changingRecord{change: func() {
					if change == "revoked" {
						require.NoError(t, r.RevokeKey(context.Background(), id))
						key = issueForTarget(t, r, 1)
					} else {
						time.Sleep(mailboxIdle)
					}
				}}
				r.record = record
				body := bankSends(t, r, "jar", "1")
				assert.Empty(t, record.added)
				pullNow(t, r, key, "")
				require.NoError(t, r.Forward(context.Background(), delivery(t, body)))
				assert.Equal(t, body, pullNow(t, r, key, "").Body.String())
				assert.Len(t, record.added, 1)
			})
		})
	}
}

// Match is asked once per delivery, holding no lock, also when a changed
// filter brings its target in only while Forward waits.
func TestMatchOfATargetThatComesInLate(t *testing.T) {
	for name, tt := range map[string]struct {
		early, match bool // whether the filter passes from the start
		hosts        []string
	}{
		"early, yes": {true, true, []string{"plain.example", "code.example"}},
		"early, no":  {true, false, []string{"plain.example"}},
		"late, yes":  {false, true, []string{"plain.example", "code.example"}},
		"late, no":   {false, false, []string{"plain.example"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var r *Relay
				asked := 0
				code := Target{URL: "https://code.example/", Match: func(e *webhook.Response) bool {
					asked++
					assert.Equal(t, "1", e.Data.Transaction.ID)
					if assert.True(t, r.gate.TryLock(), "Relay.gate is free") {
						r.gate.Unlock()
					}
					if assert.True(t, r.api.mu.TryLock(), "api.mu is free") {
						r.api.mu.Unlock()
					}

					return tt.match
				}}
				if !tt.early {
					code.Filter.Direction = Debit
				}
				r, err := New(Options{
					Accounts: []string{"jar"},
					Targets:  []Target{{URL: "https://plain.example/"}, code},
					API:      &APIOptions{IngressURL: "https://relay.example/hook", AdminSecret: NewSecret(adminSecret)},
				})
				require.NoError(t, err)
				l := &attemptLog{answer: answerWith(ok200)}
				r.send = l.send
				r.record = &changingRecord{change: func() {
					path := pathTargets + "/" + r.Targets()[1].ID
					require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, path, adminSecret, `{"filter":{}}`).Code)
				}}
				bankSends(t, r, "jar", "1")
				synctest.Wait()
				assert.ElementsMatch(t, tt.hosts, l.hosts)
				assert.Equal(t, 1, asked)
			})
		})
	}
}

// While another URL takes a slot, every event is queued for one of the two
// addresses: it is delivered there, or counted as dropped with its queue.
func TestEveryEventGoesToOneOfTwoAddresses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, _, w := heldKeyTarget(t, 1)
		w.letGo()
		r.api.write = func(string, []byte) error { return nil }
		r.send = (&attemptLog{answer: answerWith(ok200)}).send
		count := func(tg *target) uint64 {
			tg.mu.Lock()
			defer tg.mu.Unlock()

			return tg.delivered + tg.dropped
		}
		for round := range 200 {
			old := r.registrations(false)[0].target
			before := count(old)
			next, aerr := r.api.newDynamicTarget(ownerAdmin, "https://next.example/")
			require.Nil(t, aerr)
			changed := make(chan error, 1)
			go func() {
				changed <- r.api.changeTargets(context.Background(), func(gs []registration) ([]registration, error) {
					gs[0].replaces, gs[0].target = gs[0].target, next

					return gs, nil
				})
			}()
			bankSends(t, r, "jar", newTargetID())
			require.NoError(t, <-changed)
			synctest.Wait()
			require.EqualValues(t, 1, count(old)-before+count(next), "round %d", round)
		}
	})
}

// The queue of a target that is removed, or whose key is gone, is one
// report: the target's id and how many events it had.
func TestDroppedQueueIsReportedOnce(t *testing.T) {
	for name, tt := range map[string]struct {
		queued int
		save   error
		change func(t *testing.T, r *Relay, key, id, target string)
		why    string // "" for no report
	}{
		"removed": {2, nil, removeTarget, "the target was removed"},
		"cleared": {2, nil, func(t *testing.T, r *Relay, key, _, _ string) {
			call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":""}`)
		}, "the target was removed"},
		"replaced": {2, nil, func(t *testing.T, r *Relay, key, _, _ string) {
			call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
		}, "the target was removed"},
		"revoked": {2, nil, revokeForTarget, "the key was revoked or expired"},
		"expired": {2, nil, func(t *testing.T, r *Relay, _, id, _ string) {
			expiry := time.Now().Add(time.Second)
			_, err := r.UpdateKey(context.Background(), id, KeyUpdate{ExpiresAt: &expiry})
			require.NoError(t, err)
			time.Sleep(2 * time.Second)
			_, err = r.IssueKey(context.Background(), KeyRequest{})
			require.NoError(t, err)
		}, "the key was revoked or expired"},
		"paused": {2, nil, pauseTarget, "the target was paused"},
		"paused twice": {2, nil, func(t *testing.T, r *Relay, key, id, target string) {
			pauseTarget(t, r, key, id, target)
			pauseTarget(t, r, key, id, target)
		}, "the target was paused"},
		"paused, then removed": {2, nil, func(t *testing.T, r *Relay, key, id, target string) {
			pauseTarget(t, r, key, id, target)
			removeTarget(t, r, key, id, target)
		}, "the target was paused"},
		"paused, nothing queued":         {0, nil, pauseTarget, ""},
		"the pause cannot be saved":      {2, errState, pauseTarget, ""},
		"removed, nothing queued":        {0, nil, removeTarget, ""},
		"revoked, nothing queued":        {0, nil, revokeForTarget, ""},
		"the revocation cannot be saved": {2, errState, revokeForTarget, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 1)
				w.letGo()
				r.send = (&attemptLog{answer: answerWith(classify(503))}).send
				for i := range tt.queued {
					bankSends(t, r, "jar", string(rune('1'+i)))
				}
				synctest.Wait()
				target := r.Targets()[0].ID
				require.Equal(t, tt.queued, r.Targets()[0].Queued)
				var log errs
				r.onError = log.add
				if tt.save != nil {
					r.api.write = func(string, []byte) error { return tt.save }
				}
				tt.change(t, r, key, id, target)
				synctest.Wait()
				want := ""
				if tt.why != "" {
					want = "relay: events dropped from the queue of target " + target + ": 2 (" + tt.why + ")\n"
				}
				// The API reports a state file it could not write, too.
				assert.Equal(t, want, strings.ReplaceAll(log.text(), errState.Error()+"\n", ""))
				shutdownNow(t, r)
			})
		})
	}
}

func removeTarget(t *testing.T, r *Relay, key, _, target string) {
	t.Helper()
	call(t, r.APIHandler(), http.MethodDelete, pathTargets+"/"+target, key, "")
}

func pauseTarget(t *testing.T, r *Relay, key, _, target string) {
	t.Helper()
	call(t, r.APIHandler(), http.MethodPatch, pathTargets+"/"+target, key, `{"paused":true}`)
}

func revokeForTarget(_ *testing.T, r *Relay, _, id, _ string) {
	_ = r.RevokeKey(context.Background(), id)
}

func TestReportOfADroppedQueueEscapesTheID(t *testing.T) {
	r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
	var log errs
	r.onError = log.add
	require.NoError(t, r.api.lockChanges(context.Background()))
	r.api.closeQueue(&target{id: "a\u0085b", host: "host.example", waiting: []*job{{}}}, true, whyRemoved)
	r.api.unlockChanges()
	assert.Equal(t, `relay: events dropped from the queue of target a\u{85}b: 1 (the target was removed)`+"\n", log.text())
}

// lateMatch is a relay with two targets from code, which no event passes
// until late lets them have it, and a key that pulls. Each target's Match
// calls its function.
func lateMatch(t *testing.T, match ...func() bool) (r *Relay, l *attemptLog, key string, late func(i int)) {
	t.Helper()
	opts := Options{
		Accounts: []string{"jar"},
		API:      &APIOptions{IngressURL: "https://relay.example/hook", AdminSecret: NewSecret(adminSecret)},
	}
	for i, f := range match {
		opts.Targets = append(opts.Targets, Target{
			URL:    "https://" + string(rune('a'+i)) + ".example/",
			Filter: Filter{Direction: Debit},
			Match:  func(*webhook.Response) bool { return f() },
		})
	}
	r, err := New(opts)
	require.NoError(t, err)
	l = &attemptLog{answer: answerWith(ok200)}
	r.send = l.send
	key = issueForTarget(t, r, 1)
	require.Equal(t, http.StatusNoContent, pullNow(t, r, key, "").Code)

	return r, l, key, func(i int) {
		path := pathTargets + "/" + r.Targets()[i].ID
		require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, path, adminSecret, `{"filter":{}}`).Code)
	}
}

// Each round of late answers may bring in one more target. The event is
// queued once, after the last of them.
func TestFiltersChangeWhileLateMatchesAreAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var late func(int)
		var asked []string
		r, l, key, change := lateMatch(t,
			func() bool { asked = append(asked, "a"); late(1); return true },
			func() bool { asked = append(asked, "b"); return true },
		)
		late = change
		record := &changingRecord{change: func() { late(0) }}
		r.record = record
		body := bankSends(t, r, "jar", "1")
		synctest.Wait()
		assert.Equal(t, []string{"a", "b"}, asked)
		assert.ElementsMatch(t, []string{"a.example", "b.example"}, l.hosts)
		assert.Len(t, record.added, 1)

		got := pullNow(t, r, key, "")
		assert.Equal(t, body, got.Body.String())
		assert.Regexp(t, `\.1$`, cursorOf(got), "numbered once")
		assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "after="+cursorOf(got)).Code)
	})
}

// An event whose late Match outlasts the relay is refused whole: the bank
// delivers it to the next instance.
func TestShutdownDuringALateMatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r *Relay
		var log errs
		built, l, _, late := lateMatch(t, func() bool {
			assert.NoError(t, r.Shutdown(context.Background()))

			return true
		})
		r = built
		r.onError = log.add
		record := &changingRecord{change: func() { late(0) }}
		r.record = record
		d := delivery(t, stmt("jar", "1", 100))
		require.ErrorIs(t, r.Forward(context.Background(), d), webhook.ErrShuttingDown)
		synctest.Wait()
		assert.Empty(t, l.hosts)
		assert.Zero(t, r.Targets()[0].Queued)
		assert.Empty(t, record.added)
		assert.False(t, r.memory.Has(recordKey(d)))
		assert.Empty(t, log.text(), "nothing was queued, so nothing is dropped")
	})
}
