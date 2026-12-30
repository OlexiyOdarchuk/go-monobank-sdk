package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relayseal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func stmt(account, id string, amount int64) string {
	return fmt.Sprintf(`{"type":"StatementItem","data":{"account":%q,"statementItem":{"id":%q,"time":%d,"amount":%d,"currencyCode":980,"mcc":5411,"hold":false}}}`,
		account, id, time.Now().Unix(), amount)
}

// delivery is what the handler would pass for body.
func delivery(t *testing.T, body string, hops ...string) *webhook.RelayDelivery {
	t.Helper()
	// As the handler: nil for a type the SDK does not know, or a body
	// Parse refuses.
	ev, err := webhook.Parse([]byte(body))
	if err != nil {
		ev = nil
	}
	h := http.Header{"X-Sign": {"c2lnbg=="}, "X-Key-Id": {"k1"}}
	if len(hops) > 0 {
		h[HopsHeader] = hops
	}

	return &webhook.RelayDelivery{Header: h, Body: []byte(body), Event: ev, Arrived: time.Now()}
}

// attemptLog is a fake sender: it records each attempt and answers with
// answer.
type attemptLog struct {
	mu       sync.Mutex
	at       []time.Time
	hosts    []string
	forwards []*forward
	answer   func(ctx context.Context, n int) outcome
}

func (l *attemptLog) send(ctx context.Context, t *target, f *forward) outcome {
	l.mu.Lock()
	l.at = append(l.at, time.Now())
	l.hosts = append(l.hosts, t.host)
	l.forwards = append(l.forwards, f)
	n := len(l.at)
	l.mu.Unlock()

	return l.answer(ctx, n)
}

func (l *attemptLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return len(l.at)
}

func answerWith(o outcome) func(context.Context, int) outcome {
	return func(context.Context, int) outcome { return o }
}

var ok200 = outcome{kind: delivered}

func newRelay(t *testing.T, opts Options, l *attemptLog) *Relay {
	t.Helper()
	if !opts.AnyAccount && opts.Owner == nil && opts.Accounts == nil {
		opts.AnyAccount = true
	}
	if opts.Targets == nil {
		opts.Targets = []Target{{URL: "https://a.example/secret-path"}}
	}
	r, err := New(opts)
	require.NoError(t, err)
	r.send = l.send

	return r
}

// errs collects OnError calls.
type errs struct {
	mu  sync.Mutex
	all []error
}

func (e *errs) add(err error) {
	e.mu.Lock()
	e.all = append(e.all, err)
	e.mu.Unlock()
}

func (e *errs) text() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var b strings.Builder
	for _, err := range e.all {
		b.WriteString(err.Error())
		b.WriteString("\n")
	}

	return b.String()
}

// counters is s without what says which target it is.
func counters(s TargetStatus) TargetStatus {
	s.ID, s.Owner = "", ""

	return s
}

func shutdownNow(t *testing.T, r *Relay) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = r.Shutdown(ctx)
}

func TestFailingTargetIsTriedAt60And600SecondsThenDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(outcome{kind: retry, reason: "HTTP 503"})}
		var log errs
		r := newRelay(t, Options{OnError: log.add}, l)
		start := time.Now()
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx1", -100))))
		time.Sleep(time.Hour)
		synctest.Wait()

		require.Equal(t, 3, l.count())
		assert.Equal(t, time.Duration(0), l.at[0].Sub(start))
		assert.Equal(t, 60*time.Second, l.at[1].Sub(l.at[0]))
		assert.Equal(t, 600*time.Second, l.at[2].Sub(l.at[1]))
		st := r.Targets()[0]
		assert.Equal(t, TargetStatus{Host: "a.example", Dropped: 1}, counters(st))
		assert.Contains(t, log.text(), "a.example after 3 attempts: HTTP 503")
		assert.NotContains(t, log.text(), "secret-path")
		assert.False(t, r.targets[0].running, "an idle target has no goroutine")
	})
}

func TestSlowAttemptDelaysItsRetryFromItsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: func(context.Context, int) outcome {
			time.Sleep(3 * time.Second)
			return outcome{kind: retry, reason: "timeout"}
		}}
		r := newRelay(t, Options{}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx1", -100))))
		time.Sleep(time.Hour)
		synctest.Wait()
		require.Equal(t, 3, l.count())
		assert.Equal(t, 63*time.Second, l.at[1].Sub(l.at[0]))
		assert.Equal(t, 603*time.Second, l.at[2].Sub(l.at[1]))
	})
}

func TestAnswersThatAreNotRetriedAreTriedOnce(t *testing.T) {
	for _, status := range []int{400, 301, 302, 404, 410} {
		synctest.Test(t, func(t *testing.T) {
			l := &attemptLog{answer: answerWith(classify(status))}
			r := newRelay(t, Options{}, l)
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx1", -100))))
			time.Sleep(time.Hour)
			synctest.Wait()
			assert.Equal(t, 1, l.count(), "status %d", status)
			assert.Equal(t, uint64(1), r.Targets()[0].Dropped)
		})
	}
}

func TestWhichAnswersAreRetried(t *testing.T) {
	for status, want := range map[int]outcomeKind{
		200: delivered, 202: delivered, 204: delivered, 299: delivered,
		408: retry, 429: retry, 500: retry, 502: retry, 503: retry, 599: retry,
		300: refused, 302: refused, 304: refused, 400: refused, 401: refused, 403: refused, 404: refused,
		600: refused, 700: refused, 999: refused, // no class of RFC 9110, so not a 5xx
	} {
		assert.Equal(t, want, classify(status).kind, "status %d", status)
	}
}

func TestAtMostFourDeliveriesAreInFlightPerTarget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var running, peak atomic.Int32
		l := &attemptLog{answer: func(context.Context, int) outcome {
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			<-release
			running.Add(-1)
			return ok200
		}}
		r := newRelay(t, Options{}, l)
		for i := range 6 {
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("tx", i), -100))))
		}
		synctest.Wait()
		st := r.Targets()[0]
		assert.Equal(t, 4, st.InFlight)
		assert.Equal(t, 2, st.Queued)
		close(release)
		synctest.Wait()
		assert.Equal(t, int32(4), peak.Load())
		assert.Equal(t, TargetStatus{Host: "a.example", Delivered: 6}, counters(r.Targets()[0]))
		assert.False(t, r.targets[0].running)
	})
}

func TestFullQueueDropsItsOldestDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		l := &attemptLog{answer: func(context.Context, int) outcome { <-release; return ok200 }}
		var log errs
		r := newRelay(t, Options{OnError: log.add}, l)
		total := maxInFlight + maxQueued + 1
		for i := range total {
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("tx", i), -100))))
			synctest.Wait()
		}
		st := r.Targets()[0]
		assert.Equal(t, maxQueued, st.Queued)
		assert.Equal(t, uint64(1), st.Dropped)
		assert.Contains(t, log.text(), "a.example is full")
		close(release)
		synctest.Wait()
		// The oldest waiting one (the fifth sent) is the one dropped.
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, f := range l.forwards {
			assert.NotContains(t, string(f.body), `"tx4"`)
		}
		assert.Len(t, l.forwards, total-1)
	})
}

func TestHopsGoUpByOneAndStopAtTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{}, l)
		for i, hops := range [][]string{nil, {"0"}, {"3"}} {
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("ok", i), -1), hops...)))
		}
		for i, hops := range [][]string{{"4"}, {"17"}, {"+1"}, {"-1"}, {" 1"}, {"1", "1"}, {""}, {"0x1"}, {"99999999999999999999"}} {
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("no", i), -1), hops...)))
		}
		synctest.Wait()
		require.Equal(t, 3, l.count())
		got := []int{l.forwards[0].hops, l.forwards[1].hops, l.forwards[2].hops}
		assert.ElementsMatch(t, []int{1, 1, 4}, got)
	})
}

func TestEachTargetGetsWhatItsFilterAndMatchLetThrough(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Targets: []Target{
			{URL: "https://all.example/"},
			{URL: "https://credit.example/", Filter: Filter{Direction: Credit}},
			{URL: "https://big.example/", Match: func(e *webhook.Response) bool {
				return e.Data.Transaction.Amount.Minor <= -1000
			}},
		}}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "in", 500))))
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "big", -5000))))
		require.NoError(t, r.Forward(context.Background(), delivery(t, `{"type":"Future","data":{}}`)))
		synctest.Wait()
		l.mu.Lock()
		defer l.mu.Unlock()
		var got []string
		for i, h := range l.hosts {
			got = append(got, h+" "+string(l.forwards[i].body)[:5])
		}
		assert.ElementsMatch(t, []string{
			"all.example {\"typ", "all.example {\"typ", "all.example {\"typ",
			"credit.example {\"typ", "big.example {\"typ",
		}, got)
		assert.Equal(t, uint64(3), r.Targets()[0].Delivered)
		assert.Equal(t, uint64(1), r.Targets()[1].Delivered)
		assert.Equal(t, uint64(1), r.Targets()[2].Delivered)
	})
}

func TestEventIsQueuedOnceWhateverTheRedeliveries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{}, l)
		body := stmt("a", "tx1", -100)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				assert.NoError(t, r.Forward(context.Background(), delivery(t, body)))
			})
		}
		wg.Wait()
		require.NoError(t, r.Forward(context.Background(), delivery(t, body)))
		synctest.Wait()
		assert.Equal(t, 1, l.count())
	})
}

// fakeRecord is a webhook.ContextDeduper.
type fakeRecord struct {
	mu     sync.Mutex
	keys   map[string]bool
	hasErr error
	addErr error
	has    int
}

func (f *fakeRecord) Has(_ context.Context, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.has++
	if f.hasErr != nil {
		return false, f.hasErr
	}

	return f.keys[key], nil
}

func (f *fakeRecord) Add(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.addErr != nil {
		return f.addErr
	}
	if f.keys == nil {
		f.keys = map[string]bool{}
	}
	f.keys[key] = true

	return nil
}

func TestRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		rec := &fakeRecord{}
		r := newRelay(t, Options{Record: rec, Targets: []Target{{URL: "https://a.example/", Filter: Filter{Direction: Debit}}}}, l)

		// Kept under "relay|<account>|<id>"; an event with no id under the
		// hash of its body.
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx1", -100))))
		noID := `{"type":"StatementItem","data":{"account":"a","statementItem":{"amount":-1}}}`
		require.NoError(t, r.Forward(context.Background(), delivery(t, noID)))
		assert.True(t, rec.keys["relay|a|tx1"])
		assert.True(t, rec.keys["relay|sha256:"+sha256Hex(noID)])

		// An event no target wants is neither queued nor recorded.
		rec.has = 0
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "credit", 100))))
		assert.Zero(t, rec.has)
		assert.Equal(t, 2, r.memory.Len())

		// Seen by the persistent record (another instance, a restart).
		rec.keys["relay|a|tx2"] = true
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx2", -100))))

		// Has fails: an error the handler answers 503 (a temporary failure,
		// the bank delivers the event again), nothing queued.
		rec.hasErr = errors.New("store down")
		err := r.Forward(context.Background(), delivery(t, stmt("a", "tx3", -100)))
		require.ErrorIs(t, err, rec.hasErr)
		assert.NotErrorIs(t, err, webhook.ErrShuttingDown)
		_, temporary := errors.AsType[*relayseal.Temporary](err)
		assert.True(t, temporary, "the handler answers 503")
		assert.EqualError(t, err, "relay: record check: store down")

		// Add fails: queued all the same, and reported.
		rec.hasErr = nil
		rec.addErr = errors.New("store full")
		var log errs
		r.onError = log.add
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx4", -100))))
		assert.Contains(t, log.text(), "store full")
		// The memory record still keeps it out.
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx4", -100))))

		synctest.Wait()
		assert.Equal(t, 3, l.count(), "tx1, the event without an id, tx4")
	})
}

// blockingRecord holds Has until release is closed, so a second Forward of
// the same event waits for the first.
type blockingRecord struct {
	entered chan struct{}
	release chan struct{}
}

func (b blockingRecord) Has(context.Context, string) (bool, error) {
	close(b.entered)
	<-b.release

	return false, nil
}

func (blockingRecord) Add(context.Context, string) error { return nil }

// A Forward whose context ends while it waits for a concurrent delivery of
// the same event fails with an error the handler answers 503: the wait is
// temporary, as a failing record store is. The error still names the
// context error and no store.
func TestForwardWaitingForTheSameEventIsATemporaryFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
		want error
	}{
		{"canceled", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			return ctx, cancel
		}, context.Canceled},
		{"deadline", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := blockingRecord{entered: make(chan struct{}), release: make(chan struct{})}
			r := newRelay(t, Options{Record: rec}, &attemptLog{answer: answerWith(ok200)})
			first := make(chan error, 1)
			go func() { first <- r.Forward(context.Background(), delivery(t, stmt("a", "tx1", -100))) }()
			<-rec.entered

			ctx, cancel := tc.ctx()
			defer cancel()
			err := r.Forward(ctx, delivery(t, stmt("a", "tx1", -100)))
			require.ErrorIs(t, err, tc.want)
			assert.NotErrorIs(t, err, webhook.ErrShuttingDown)
			_, temporary := errors.AsType[*relayseal.Temporary](err)
			assert.True(t, temporary, "the handler answers 503")
			assert.EqualError(t, err, "relay: wait for a concurrent delivery of the same event: "+tc.want.Error())

			close(rec.release)
			require.NoError(t, <-first)
		})
	}
}

func TestShutdownWaitsForQueuedDeliveriesUpToTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: func(context.Context, int) outcome {
			time.Sleep(2 * time.Second)
			return ok200
		}}
		r := newRelay(t, Options{}, l)
		for i := range 6 {
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("tx", i), -1))))
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, r.Shutdown(ctx))
		assert.Equal(t, 4*time.Second, time.Since(start), "4 at a time, 2 s each")
		assert.Equal(t, TargetStatus{Host: "a.example", Delivered: 6}, counters(r.Targets()[0]))
		assert.True(t, r.Stopping())
		assert.ErrorIs(t, r.Forward(context.Background(), delivery(t, stmt("a", "late", -1))), webhook.ErrShuttingDown)
	})
}

func TestShutdownDoesNotWaitForRetriesDueAfterItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(outcome{kind: retry, reason: "HTTP 500"})}
		var log errs
		r := newRelay(t, Options{OnError: log.add}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx", -1))))
		synctest.Wait()
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, r.Shutdown(ctx))
		assert.Zero(t, time.Since(start))
		assert.Equal(t, TargetStatus{Host: "a.example", Dropped: 1}, counters(r.Targets()[0]))
		assert.Contains(t, log.text(), "1 deliveries to a.example not sent")
	})
}

func TestShutdownCancelsWhatIsInFlightWhenItsContextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: func(ctx context.Context, _ int) outcome {
			<-ctx.Done()
			return outcome{kind: retry, reason: "network error"}
		}}
		r := newRelay(t, Options{}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx1", -1))))
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx2", -1))))
		synctest.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		start := time.Now()
		require.ErrorIs(t, r.Shutdown(ctx), context.DeadlineExceeded)
		assert.Equal(t, 3*time.Second, time.Since(start))
		assert.Equal(t, TargetStatus{Host: "a.example", Dropped: 2}, counters(r.Targets()[0]))
	})
}

func TestSecondShutdownWaitsForTheFirstAndDropsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: func(context.Context, int) outcome {
			time.Sleep(time.Second)
			return ok200
		}}
		r := newRelay(t, Options{}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx", -1))))
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				assert.NoError(t, r.Shutdown(ctx))
			})
		}
		wg.Wait()
		assert.Equal(t, TargetStatus{Host: "a.example", Delivered: 1}, counters(r.Targets()[0]))
	})
}

// A delivery racing Shutdown on many goroutines is either queued, and
// then sent or counted as dropped, or refused with ErrShuttingDown so the
// bank delivers it again: nothing is lost without a trace.
func TestDeliveriesRacingShutdownAreSentOrRefused(t *testing.T) {
	for range 20 {
		var sent atomic.Int64
		l := &attemptLog{answer: func(context.Context, int) outcome { sent.Add(1); return ok200 }}
		r := newRelay(t, Options{}, l)
		var accepted, refused atomic.Int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range 64 {
			wg.Go(func() {
				<-start
				err := r.Forward(context.Background(), delivery(t, stmt("a", fmt.Sprint("tx", i), -1)))
				switch {
				case err == nil:
					accepted.Add(1)
				case errors.Is(err, webhook.ErrShuttingDown):
					refused.Add(1)
				default:
					t.Error(err)
				}
			})
		}
		close(start)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		require.NoError(t, r.Shutdown(ctx))
		cancel()
		wg.Wait()
		st := r.Targets()[0]
		assert.Equal(t, int64(64), accepted.Load()+refused.Load())
		assert.Equal(t, accepted.Load(), int64(st.Delivered+st.Dropped))
		assert.Equal(t, sent.Load(), int64(st.Delivered))
	}
}

func TestEventsOfOtherTypesGoOnlyToEmptyFilters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Targets: []Target{
			{URL: "https://all.example/"},
			{URL: "https://debit.example/", Filter: Filter{Direction: Debit}},
		}}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, `{"type":"Future","data":{"x":1}}`)))
		synctest.Wait()
		assert.Equal(t, []string{"all.example"}, l.hosts)
	})
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))

	return hex.EncodeToString(sum[:])
}

// An event the SDK cannot parse is relayed by its body to the targets
// whose filter does not test the broken key, once.
func TestUnparsedEventGoesToFiltersThatDoNotTestTheBrokenKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Accounts: []string{"acc"}, Targets: []Target{
			{URL: "https://all.example/"},
			{URL: "https://acc.example/", Filter: Filter{Accounts: []string{"acc"}}},
			{URL: "https://min.example/", Filter: Filter{MinAmount: ptr[int64](1)}},
			{URL: "https://code.example/", Match: func(*webhook.Response) bool { return true }},
		}}, l)
		body := `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"x","amount":1.5}}}`
		d := delivery(t, `{"type":"StatementItem","data":{"account":"acc","statementItem":{}}}`)
		d.Body, d.Event = []byte(body), nil
		for range 3 {
			require.NoError(t, r.Forward(context.Background(), d))
		}
		synctest.Wait()
		assert.ElementsMatch(t, []string{"all.example", "acc.example"}, l.hosts)
		assert.True(t, r.memory.Has("relay|sha256:"+sha256Hex(body)))
	})
}

// monobank support (December 2026) said a transaction id is unique
// across the client's accounts ("every value is unique"). Even if two
// accounts carried the same id, each is relayed, as monobank-rs keys
// them by account and id.
func TestSameIDOnTwoAccounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("card", "tx", -100))))
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("jar", "tx", 100))))
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("jar", "tx", 100))))
		synctest.Wait()
		require.Equal(t, 2, l.count())
		assert.True(t, r.memory.Has("relay|card|tx"))
		assert.True(t, r.memory.Has("relay|jar|tx"))
	})
}

// A Shutdown whose context has ended already still stops the relay.
func TestShutdownWithAnEndedContextStillStops(t *testing.T) {
	for range 500 {
		r, err := New(Options{AnyAccount: true, Targets: []Target{{URL: "https://a.example/"}}})
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = r.Shutdown(ctx)
		require.True(t, r.Stopping())
		require.ErrorIs(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx", -1))), webhook.ErrShuttingDown)
	}
	// Also while another Shutdown holds the relay.
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: func(context.Context, int) outcome { time.Sleep(time.Minute); return ok200 }}
		r := newRelay(t, Options{}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx", -1))))
		go func() { _ = r.Shutdown(context.Background()) }()
		synctest.Wait()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		require.ErrorIs(t, r.Shutdown(ctx), context.Canceled)
		assert.True(t, r.Stopping())
		time.Sleep(2 * time.Minute)
		synctest.Wait()
	})
}

// A panicking OnError neither crashes a delivery goroutine nor changes
// what Forward returns; it is called once per event.
func TestPanickingOnErrorIsRecovered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		onError := func(error) { calls.Add(1); panic("hook") }
		l := &attemptLog{answer: answerWith(classify(400))}
		r := newRelay(t, Options{OnError: onError}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("a", "tx", -1))))
		synctest.Wait()
		assert.Equal(t, uint64(1), r.Targets()[0].Dropped)
		assert.Equal(t, int32(1), calls.Load())

		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { return nil, errors.New("down") }}
		r = newRelay(t, Options{Owner: info, OnError: onError}, l)
		require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("card", "tx", -1))))
		assert.Equal(t, int32(2), calls.Load())
	})
}

// Events are read by the grammar only: a broken value no filter reads
// does not hide the keys that are read.
func TestBrokenValuesElsewhereDoNotHideTheEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Accounts: []string{"acc"}, Targets: []Target{
			{URL: "https://debit.example/", Filter: Filter{Accounts: []string{"acc"}, Direction: Debit}},
		}}, l)
		deep := strings.Repeat(`[`, 10_000) + strings.Repeat(`]`, 10_000)
		for i, junk := range []string{"\"\xff\"", `"\ud800"`, `1e400`, strings.Repeat("9", 400), deep} {
			body := `{"type":"StatementItem","x":` + junk + `,"data":{"account":"acc","y":` + junk +
				`,"statementItem":{"id":"` + fmt.Sprint(i) + `","description":` + junk + `,"amount":-5},"\udfff":1}}`
			d := delivery(t, body)
			require.NoError(t, r.Forward(context.Background(), d))
		}
		synctest.Wait()
		assert.Equal(t, 5, l.count())
	})
}

// A hop count is a decimal number of at most 9 digits.
func TestHopCountHasAtMostNineDigits(t *testing.T) {
	for v, want := range map[string]int{"0": 0, "000000001": 1, "999999999": 999999999} {
		n, ok := incomingHops(http.Header{HopsHeader: {v}})
		assert.True(t, ok, v)
		assert.Equal(t, want, n, v)
	}
	for _, v := range []string{"0000000001", "1000000000", "0000000000"} {
		_, ok := incomingHops(http.Header{HopsHeader: {v}})
		assert.False(t, ok, v)
	}
}
