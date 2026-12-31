package relay

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

const (
	reportLate   = "relay: an event was not relayed: it was not known in time whether its account is the owner's"
	reportNotDue = "relay: an event was not relayed: its account is not known, " +
		"and client-info was read less than a minute ago"
)

// forwardLate is relayed for a delivery that came in d ago.
func forwardLate(t *testing.T, r *Relay, l *attemptLog, body string, d time.Duration) bool {
	t.Helper()
	before := l.count()
	del := delivery(t, body)
	del.Arrived = time.Now().Add(-d)
	require.NoError(t, r.Forward(t.Context(), del))
	synctest.Wait()

	return l.count() > before
}

func (e *errs) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()

	return len(e.all)
}

// Many times: a choice between two ready channels must not decide.
func TestEventOfAKnownAccountIsRelayedHoweverLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: ownerInfo}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		require.True(t, relayed(t, r, l, stmt("card", "first", 1)))
		for i := range 50 {
			assert.True(t, forwardLate(t, r, l, stmt("jar", string(rune('A'+i)), 1), 10*time.Second))
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		before := l.count()
		for i := range 50 {
			require.NoError(t, r.Forward(ctx, delivery(t, stmt("jar", "c"+string(rune('A'+i)), 1))))
		}
		synctest.Wait()
		assert.Equal(t, before+50, l.count(), "the context has ended")
		assert.Empty(t, log.text())
	})
}

// A read of client-info in progress holds up neither a known account nor
// the known clientId.
func TestKnownAccountDoesNotWaitForARead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			ci, err := ownerInfo(ctx)
			ci.ID = "owner"

			return ci, err
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Owner: info}, l)
		require.True(t, relayed(t, r, l, stmt("card", "1", 1)))
		time.Sleep(time.Minute)
		info.answer = func(ctx context.Context) (*bank.ClientInfo, error) {
			<-ctx.Done()

			return nil, ctx.Err()
		}
		reading := make(chan struct{})
		go func() {
			defer close(reading)
			assert.NoError(t, r.Forward(context.Background(), delivery(t, stmt("other", "2", 1))))
		}()
		synctest.Wait()
		require.Equal(t, int32(2), info.reads.Load())
		start := time.Now()
		assert.True(t, relayed(t, r, l, stmt("jar", "3", 1)))
		id, ok, problem := r.accounts.owner.clientID(t.Context())
		assert.Equal(t, "owner", id)
		assert.True(t, ok)
		require.NoError(t, problem)
		assert.Zero(t, time.Since(start))
		<-reading
		shutdownNow(t, r)
	})
}

// A late event of an unknown account starts no read, so the next event that
// is on time has the one of this minute.
func TestNoClientInfoReadAfterTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for range 50 {
			info := &fakeInfo{answer: ownerInfo}
			l := &attemptLog{answer: answerWith(ok200)}
			var log errs
			r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
			assert.False(t, forwardLate(t, r, l, stmt("jar", "late", 1), 3*time.Second))
			assert.Zero(t, info.reads.Load())
			assert.Equal(t, reportLate+"\n", log.text())
			assert.True(t, relayed(t, r, l, stmt("jar", "on time", 1)))
			assert.Equal(t, int32(1), info.reads.Load())
			assert.Equal(t, 1, log.count())
		}
	})
}

// An event that waited for another one's read is relayed by the list it
// brought, without a read of its own.
func TestEventThatWaitedForAReadIsRelayed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			time.Sleep(time.Second)

			return ownerInfo(ctx)
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		for _, account := range []string{"card", "jar"} {
			go func() { assert.NoError(t, r.Forward(context.Background(), delivery(t, stmt(account, "1", 1)))) }()
		}
		time.Sleep(2 * time.Second)
		assert.Equal(t, 2, l.count())
		assert.Equal(t, int32(1), info.reads.Load())
		assert.Empty(t, log.text())
	})
}

// An event that waited for another one's read in vain is reported.
func TestEventThatWaitedForAReadInVainIsReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
			time.Sleep(5 * time.Second) // ignores its context

			return nil, errors.New("down")
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		go func() { assert.NoError(t, r.Forward(context.Background(), delivery(t, stmt("jar", "1", 1)))) }()
		synctest.Wait()
		assert.False(t, relayed(t, r, l, stmt("jar", "2", 1)))
		synctest.Wait()
		assert.Equal(t, reportLate+"\n"+reportLate+"\n", log.text(), "one for each event")
		time.Sleep(3 * time.Second)
		assert.Equal(t, 2, log.count())
	})
}

func TestEventThatMayNotCauseAReadIsReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { return nil, errors.New("down") }}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.False(t, relayed(t, r, l, stmt("card", "1", 1)))
		assert.Equal(t, 1, log.count(), "the read that failed")
		assert.Contains(t, log.text(), "down")
		assert.False(t, relayed(t, r, l, stmt("card", "2", 1)))
		assert.Equal(t, 2, log.count())
		assert.Equal(t, 1, strings.Count(log.text(), reportNotDue))

		// The same after a read that succeeded: the jar may be new.
		time.Sleep(time.Minute)
		info.answer = ownerInfo
		assert.False(t, relayed(t, r, l, stmt("theirs", "3", 1)))
		assert.Equal(t, 2, log.count(), "a read tells it is someone else's")
		assert.False(t, relayed(t, r, l, stmt("unknown", "4", 1)))
		assert.Equal(t, 3, log.count())
		// Known to be someone else's: silent, on time or late.
		assert.False(t, relayed(t, r, l, stmt("theirs", "5", 1)))
		assert.False(t, forwardLate(t, r, l, stmt("theirs", "6", 1), 10*time.Second))
		assert.Equal(t, 3, log.count())
		assert.Equal(t, int32(2), info.reads.Load())
		for _, id := range []string{"card", "theirs", "unknown"} {
			assert.NotContains(t, log.text(), id)
		}
	})
}

// An owner's client that gives neither an answer nor an error.
func TestEmptyClientInfoIsReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { return nil, nil }}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.False(t, relayed(t, r, l, stmt("card", "1", 1)))
		assert.Equal(t, 1, log.count())
		assert.Contains(t, log.text(), "could not be read from client-info")
	})
}

// An id never changes owner, so a later list without it (an incomplete
// answer, a closed jar) takes nothing away, the clientId included.
func TestKnownAccountStaysKnownWhenALaterListLacksIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lists := func(id string, accounts ...string) func(context.Context) (*bank.ClientInfo, error) {
			return func(context.Context) (*bank.ClientInfo, error) {
				info := &bank.ClientInfo{ID: id}
				for _, a := range accounts {
					info.Accounts = append(info.Accounts, bank.Account{AccountID: a})
				}

				return info, nil
			}
		}
		info := &fakeInfo{answer: lists("owner", "one", "two")}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		require.True(t, relayed(t, r, l, stmt("one", "1", 1)))
		time.Sleep(time.Minute)
		info.answer = lists("", "three")
		require.False(t, relayed(t, r, l, stmt("theirs", "2", 1)))
		require.Equal(t, int32(2), info.reads.Load())
		for _, wait := range []time.Duration{0, time.Minute, 24 * time.Hour} {
			time.Sleep(wait)
			for _, account := range []string{"one", "two", "three"} {
				assert.True(t, relayed(t, r, l, stmt(account, "after "+wait.String(), 1)), account)
			}
		}
		id, ok, _ := r.accounts.owner.clientID(t.Context())
		assert.True(t, ok)
		assert.Equal(t, "owner", id)
		assert.Equal(t, int32(2), info.reads.Load())
		assert.Empty(t, log.text())
	})
}

// An event starts a read with 100 ms left at least.
func TestNoClientInfoReadWithLittleTimeLeft(t *testing.T) {
	for left, reads := range map[time.Duration]int32{100 * time.Millisecond: 1, 99 * time.Millisecond: 0} {
		t.Run(left.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				info := &fakeInfo{answer: ownerInfo}
				l := &attemptLog{answer: answerWith(ok200)}
				var log errs
				r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
				start := time.Now()
				assert.Equal(t, reads == 1, forwardLate(t, r, l, stmt("jar", "1", 1), 3*time.Second-left))
				assert.Zero(t, time.Since(start))
				assert.Equal(t, reads, info.reads.Load())
				if reads == 0 {
					assert.Equal(t, reportLate+"\n", log.text())
				}
				assert.True(t, relayed(t, r, l, stmt("jar", "2", 1)))
				assert.Equal(t, int32(1), info.reads.Load())
			})
		})
	}
}

// Shutdown comes while client-info is being read. An event whose account
// stays unknown is refused, so the bank repeats it for the next instance,
// and is no loss to report; one of someone else's account is not refused.
func TestEventOfAnUnknownAccountIsRefusedWhileStopping(t *testing.T) {
	for name, tt := range map[string]struct {
		answer func(context.Context) (*bank.ClientInfo, error)
		want   error
	}{
		"not read":       {func(context.Context) (*bank.ClientInfo, error) { return nil, errors.New("down") }, webhook.ErrShuttingDown},
		"someone else's": {ownerInfo, nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
					time.Sleep(time.Second)

					return tt.answer(ctx)
				}}
				l := &attemptLog{answer: answerWith(ok200)}
				var log errs
				r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
				got := make(chan error, 1)
				go func() { got <- r.Forward(context.Background(), delivery(t, stmt("theirs", "1", 1))) }()
				synctest.Wait()
				shutdownNow(t, r)
				require.ErrorIs(t, <-got, tt.want)
				assert.Empty(t, log.text())
				assert.Zero(t, l.count())
			})
		})
	}
}
