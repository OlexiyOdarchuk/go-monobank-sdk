package relay

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// slowInfo answers after d, unless its context ends first.
func slowInfo(d time.Duration) *fakeInfo {
	return &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
		select {
		case <-time.After(d):
			return ownerInfo(ctx)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
}

// The event that asked waits for 3 s and is reported. The answer comes a
// second later and serves the next events without another read: it tells
// whose account that was, the owner's or not.
func TestReadOutlivesItsEvent(t *testing.T) {
	for account, owned := range map[string]bool{"card": true, "theirs": false} {
		t.Run(account, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				info := slowInfo(4 * time.Second)
				l := &attemptLog{answer: answerWith(ok200)}
				var log errs
				r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
				start := time.Now()
				assert.False(t, relayed(t, r, l, stmt(account, "1", 1)))
				assert.Equal(t, 3*time.Second, time.Since(start))
				assert.Equal(t, reportLate+"\n", log.text())
				time.Sleep(1500 * time.Millisecond)
				assert.Equal(t, owned, relayed(t, r, l, stmt(account, "2", 1)))
				assert.True(t, relayed(t, r, l, stmt("jar", "3", 1)))
				assert.Equal(t, int32(1), info.reads.Load())
				assert.Equal(t, 1, log.count())
			})
		})
	}
}

// Nor does the read end with the context of the event.
func TestReadOutlivesTheContextOfItsEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := slowInfo(time.Second)
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		require.NoError(t, r.Forward(ctx, delivery(t, stmt("card", "1", 1))))
		assert.Equal(t, reportLate+"\n", log.text())
		time.Sleep(time.Second)
		assert.True(t, relayed(t, r, l, stmt("card", "2", 1)))
		assert.Equal(t, int32(1), info.reads.Load())
	})
}

// An event that comes during a read waits for it, and no longer than 3 s
// from its own arrival.
func TestLaterEventWaitsForTheReadInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := slowInfo(4 * time.Second)
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		go func() { assert.NoError(t, r.Forward(context.Background(), delivery(t, stmt("card", "1", 1)))) }()
		time.Sleep(2 * time.Second)
		start := time.Now()
		assert.True(t, relayed(t, r, l, stmt("card", "2", 1)))
		assert.Equal(t, 2*time.Second, time.Since(start))
		assert.Equal(t, int32(1), info.reads.Load())
		assert.Equal(t, reportLate+"\n", log.text(), "the first event")
	})
}

// A list that was asked for before an event arrived says nothing about its
// account, which may be a jar made since; one asked for after it does.
func TestReadSettlesOnlyAccountsOfEventsThatCameBeforeIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := slowInfo(time.Second)
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		forward := func(account string, arrived time.Time) {
			d := delivery(t, stmt(account, "1", 1))
			d.Arrived = arrived
			go func() { assert.NoError(t, r.Forward(context.Background(), d)) }()
		}
		before := time.Now().Add(-time.Second)
		forward("first", before)
		synctest.Wait()
		forward("before", before) // a slow body
		time.Sleep(500 * time.Millisecond)
		forward("after", time.Now())
		time.Sleep(time.Second)
		assert.Equal(t, reportNotDue+"\n", log.text(), "only the event that came after")
		for _, account := range []string{"first", "before"} {
			assert.False(t, relayed(t, r, l, stmt(account, "2", 1)))
		}
		assert.Equal(t, 1, log.count())
		assert.False(t, relayed(t, r, l, stmt("after", "2", 1)))
		assert.Equal(t, 2, log.count())
		assert.Equal(t, int32(1), info.reads.Load())
	})
}

// A read is given up after 5 s, and the next is due a minute after it began.
func TestReadIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ended := make(chan time.Time, 1)
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			<-ctx.Done()
			ended <- time.Now()

			return nil, ctx.Err()
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Owner: info}, l)
		start := time.Now()
		assert.False(t, relayed(t, r, l, stmt("card", "1", 1)))
		assert.Equal(t, 5*time.Second, (<-ended).Sub(start))
		info.answer = ownerInfo
		time.Sleep(time.Until(start.Add(time.Minute - time.Millisecond)))
		assert.False(t, relayed(t, r, l, stmt("card", "2", 1)))
		time.Sleep(time.Millisecond)
		assert.True(t, relayed(t, r, l, stmt("card", "3", 1)))
		assert.Equal(t, int32(2), info.reads.Load())
	})
}

// Shutdown ends the read at once, whether its event still waits or not, and
// returns after its goroutine: the bubble would fail for one left behind.
func TestShutdownCancelsTheRead(t *testing.T) {
	for name, after := range map[string]time.Duration{"the event waits": time.Second, "the event is gone": 3500 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var readEnded time.Time
				info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
					<-ctx.Done()
					readEnded = time.Now() // -race: Shutdown has to wait for this

					return nil, ctx.Err()
				}}
				l := &attemptLog{answer: answerWith(ok200)}
				var log errs
				r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
				got := make(chan error, 1)
				go func() { got <- r.Forward(context.Background(), delivery(t, stmt("card", "1", 1))) }()
				time.Sleep(after)
				start := time.Now()
				require.NoError(t, r.Shutdown(t.Context()))
				assert.Equal(t, start, readEnded)
				assert.Equal(t, start, time.Now())
				if after < accountsWait {
					require.ErrorIs(t, <-got, webhook.ErrShuttingDown)
					assert.Empty(t, log.text())
				} else {
					require.NoError(t, <-got)
				}

				time.Sleep(time.Hour)
				require.ErrorIs(t, r.Forward(t.Context(), delivery(t, stmt("card", "2", 1))), webhook.ErrShuttingDown)
				assert.Equal(t, int32(1), info.reads.Load(), "no read starts after Shutdown")
			})
		})
	}
}

// The read for the account-token check too, also when the relay passes on
// every account and the owner is there for the check only.
func TestShutdownCancelsTheReadOfTheAccountCheck(t *testing.T) {
	for _, anyAccount := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var ended bool
			info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
				<-ctx.Done()
				ended = true

				return nil, ctx.Err()
			}}
			var log errs
			r := newRelay(t, Options{Owner: info, AnyAccount: anyAccount, OnError: log.add, API: &APIOptions{
				IngressURL: "https://relay.example/mono/hook",
				AccountCheck: &AccountCheck{
					Options: []monobank.Option{monobank.WithHTTPClient(&http.Client{Transport: &fakeBank{}})},
				},
			}}, &attemptLog{answer: answerWith(ok200)})
			code := make(chan int, 1)
			go func() { code <- checkToken(r, ownerToken).Code }()
			time.Sleep(500 * time.Millisecond)
			require.Equal(t, int32(1), info.reads.Load())
			start := time.Now()
			require.NoError(t, r.Shutdown(t.Context()))
			assert.True(t, ended)
			assert.Equal(t, start, time.Now())
			assert.Equal(t, http.StatusServiceUnavailable, <-code)
			assert.Empty(t, log.text(), "the end of the relay is no failure of the read")
		})
	}
}

// The read has a goroutine of its own, where a panic would end the program.
func TestPanicOfTheOwnersReaderIsAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { panic(errors.New("boom")) }}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.False(t, relayed(t, r, l, stmt("card", "1", 1)))
		assert.Contains(t, log.text(), "could not be read from client-info")
		assert.Contains(t, log.text(), "panicked: boom")
		time.Sleep(time.Minute)
		info.answer = ownerInfo
		assert.True(t, relayed(t, r, l, stmt("card", "2", 1)))
	})
}

// Two checks wait for one read that fails, before or after both clients have
// left. The failure is reported once.
func TestFailedReadOfTheAccountCheckIsReportedOnce(t *testing.T) {
	for _, took := range []time.Duration{500 * time.Millisecond, 2 * time.Second} {
		synctest.Test(t, func(t *testing.T) {
			info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
				time.Sleep(took)

				return nil, errors.New("down")
			}}
			var log errs
			r := newRelay(t, Options{Owner: info, OnError: log.add, API: &APIOptions{
				IngressURL: "https://relay.example/mono/hook",
				AccountCheck: &AccountCheck{
					Options: []monobank.Option{monobank.WithHTTPClient(&http.Client{Transport: &fakeBank{}})},
				},
			}}, &attemptLog{answer: answerWith(ok200)})
			for _, token := range []string{ownerToken, otherToken} {
				go checkToken(r, token) // gives up after 1 s
			}
			time.Sleep(3 * time.Second)
			assert.Equal(t, reportClientID+"\n", log.text())
			assert.Equal(t, int32(1), info.reads.Load())
		})
	}
}

// The owner's ids do not take places among the last 1024 of other people.
func TestOwnersAccountIsNotKeptAsSomeoneElses(t *testing.T) {
	l := &attemptLog{answer: answerWith(ok200)}
	r := newRelay(t, Options{Owner: &fakeInfo{answer: ownerInfo}}, l)
	require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("card", "1", 1))))
	require.NoError(t, r.Shutdown(t.Context()))
	assert.False(t, r.owner.notOwner.has("card"))
}

const reportNoAccounts = "relay: the owner's accounts could not be read from client-info: the answer has no accounts; " +
	"events of accounts not known yet are not relayed until a later read"

// The owner has an account at least, so an answer without any is not a list
// that an account can be missing from. What it does name counts.
func TestClientInfoWithoutAccountsIsAFailedRead(t *testing.T) {
	for name, answer := range map[string]*bank.ClientInfo{
		"absent":    {},
		"empty":     {Accounts: bank.Accounts{}},
		"only jars": {ID: ownerID, Jars: bank.Jars{{ID: "jar"}}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { return answer, nil }}
				l := &attemptLog{answer: answerWith(ok200)}
				var log errs
				r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
				assert.False(t, relayed(t, r, l, stmt("card", "1", 1)))
				assert.Equal(t, reportNoAccounts+"\n", log.text())
				assert.Equal(t, len(answer.Jars) > 0, relayed(t, r, l, stmt("jar", "2", 1)))

				time.Sleep(time.Minute)
				synctest.Wait()
				info.answer = ownerInfo
				assert.True(t, relayed(t, r, l, stmt("card", "3", 1)), "card is not kept as someone else's")
			})
		})
	}
}

// The event of a jar that such an answer names is relayed.
func TestJarOfClientInfoWithoutAccountsIsRelayed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
			return &bank.ClientInfo{Jars: bank.Jars{{ID: "jar"}}}, nil
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.True(t, relayed(t, r, l, stmt("jar", "1", 1)))
		assert.Empty(t, log.text())
	})
}

// The account-token check uses the clientId of such an answer if it has one,
// and else reports the failure.
func TestClientIDOfClientInfoWithoutAccounts(t *testing.T) {
	for _, id := range []string{ownerID, ""} {
		o := newOwner(&fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { return &bank.ClientInfo{ID: id}, nil }})
		got, ok, problem := o.clientID(t.Context())
		assert.Equal(t, id, got)
		assert.Equal(t, id != "", ok)
		if ok {
			assert.NoError(t, problem)
		} else {
			assert.EqualError(t, problem, reportClientID)
		}
	}
}

// ownReader is a reader of the caller's around the SDK's client.
type ownReader struct {
	*personal.Client
	marked bool
}

func (o *ownReader) ClientInfo(ctx context.Context) (*bank.ClientInfo, error) {
	o.marked = noretry.Is(ctx)

	return o.Client.ClientInfo(ctx)
}

// One read is one request, also when the bank answers what the SDK's client
// would repeat. A reader of the caller's own decides that itself.
func TestReadIsOneRequest(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests} {
		for _, own := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				client := personal.New("tok",
					monobank.WithBaseURL("http://127.0.0.1:1"),
					monobank.WithRateLimiter(monobank.NewLimiter(time.Minute, 10)),
					monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
						calls++
						rec := httptest.NewRecorder()
						rec.WriteHeader(status)

						return rec.Result(), nil
					})))
				reader := &ownReader{Client: client}
				var owner ClientInfoReader = client
				if own {
					owner = reader
				}
				read := func() *Relay {
					calls = 0

					return newRelay(t, Options{Owner: owner}, &attemptLog{answer: answerWith(ok200)})
				}

				r := read()
				require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("card", "1", 1))))
				require.NoError(t, r.Shutdown(t.Context()))
				assert.Equal(t, own, calls > 1, "event: %d calls after HTTP %d", calls, status)

				r = read()
				_, ok, _ := r.owner.clientID(t.Context())
				assert.False(t, ok)
				assert.Equal(t, own, calls > 1, "check: %d calls after HTTP %d", calls, status)
				assert.False(t, reader.marked)
			})
		}
	}
}

// deafInfo answers after d and ignores its context.
func deafInfo(d time.Duration) *fakeInfo {
	return &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
		time.Sleep(d)

		return ownerInfo(ctx)
	}}
}

// A reader that ignores its context holds Shutdown until its deadline and no
// longer, and nothing else waits for it: what was lost is reported at once.
func TestShutdownDoesNotOutwaitADeafReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lossAt time.Time
		l := &attemptLog{answer: answerWith(outcome{kind: retry, reason: "HTTP 503"})}
		r := newRelay(t, Options{Owner: deafInfo(time.Hour), Accounts: []string{"known"}, OnError: func(err error) {
			if strings.Contains(err.Error(), "not sent before Shutdown ended") {
				lossAt = time.Now()
			}
		}}, l)
		require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("known", "1", 1))))
		require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("card", "2", 1))))
		start := time.Now()
		for range 2 { // the second call finds the reader still there
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			require.ErrorIs(t, r.Shutdown(ctx), context.DeadlineExceeded)
			cancel()
		}
		assert.Equal(t, 10*time.Second, time.Since(start))
		assert.Equal(t, start, lossAt)

		time.Sleep(time.Hour) // the late answer changes memory only
		require.NoError(t, r.Shutdown(t.Context()))
		assert.Equal(t, 1, l.count())
	})
}

func TestShutdownFromTheReaderEndsAtItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r *Relay
		got := make(chan error, 1)
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			got <- r.Shutdown(ctx)

			return nil, errors.New("down")
		}}
		r = newRelay(t, Options{Owner: info}, &attemptLog{answer: answerWith(ok200)})
		start := time.Now()
		require.ErrorIs(t, r.Forward(context.Background(), delivery(t, stmt("card", "1", 1))), webhook.ErrShuttingDown)
		require.ErrorIs(t, <-got, context.DeadlineExceeded)
		assert.Equal(t, time.Second, time.Since(start))
	})
}

// runtime.Goexit (t.FailNow in a test's reader, for one) ends the goroutine
// without an answer. That is a failed read, and the next one is made.
func TestReaderThatExitsItsGoroutineIsAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { runtime.Goexit(); return nil, nil }}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		start := time.Now()
		assert.False(t, relayed(t, r, l, stmt("card", "1", 1)))
		assert.Zero(t, time.Since(start))
		assert.Contains(t, log.text(), "could not be read from client-info")
		time.Sleep(time.Minute)
		_, ok, problem := r.owner.clientID(t.Context())
		assert.False(t, ok)
		require.EqualError(t, problem, reportClientID)
		time.Sleep(time.Minute)
		info.answer = ownerInfo
		assert.True(t, relayed(t, r, l, stmt("card", "2", 1)))
	})
}

// The event that asked is gone when the read fails. The next ones say why
// client-info is of no help, until a read succeeds.
func TestLateFailureIsToldByTheNextEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down := errors.New("HTTP 403 bad token")
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
			time.Sleep(4 * time.Second)

			return nil, down
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.False(t, relayed(t, r, l, stmt("card", "1", 1)))
		time.Sleep(10 * time.Second)
		assert.Equal(t, reportLate+"\n", log.text(), "the read reports nothing itself")
		for i, id := range []string{"2", "3"} {
			assert.False(t, relayed(t, r, l, stmt("card", id, 1)))
			require.Len(t, log.all, i+2, "one report for each event")
			require.ErrorIs(t, log.all[i+1], errAccountNotDue)
			require.ErrorIs(t, log.all[i+1], down)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		info.answer = ownerInfo
		assert.True(t, relayed(t, r, l, stmt("card", "4", 1)))
		d := delivery(t, stmt("new", "5", 1))
		require.NoError(t, r.Forward(t.Context(), d))
		assert.Equal(t, 4, log.count())
		require.NotErrorIs(t, log.all[3], down)
	})
}
