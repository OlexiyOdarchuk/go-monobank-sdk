package monobank

import (
	"container/list"
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retrywait"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func at(d time.Duration) time.Time { return t0.Add(d) }

// first reports whether it is the turn of a waiting call.
func first(turn *list.Element) bool {
	select {
	case <-turn.Value.(chan struct{}):
		return true
	default:
		return false
	}
}

// join is enter for a call that has to wait.
func join(t *testing.T, l *Limiter, now time.Time) *list.Element {
	t.Helper()
	turn, err := l.enter(now, time.Time{})
	require.NoError(t, err)
	require.NotNil(t, turn)

	return turn
}

// goes asserts that a call takes a token at now without waiting.
func goes(t *testing.T, l *Limiter, now time.Time) {
	t.Helper()
	turn, err := l.enter(now, time.Time{})
	require.NoError(t, err)
	require.Nil(t, turn)
}

func TestLimiter_queue(t *testing.T) {
	l := NewLimiter(time.Minute, 1)
	goes(t, l, t0)
	a, b, c := join(t, l, t0), join(t, l, t0), join(t, l, t0)
	assert.True(t, first(a))
	assert.False(t, first(b))
	assert.Equal(t, time.Minute, l.take(t0, a))
	assert.Equal(t, time.Second, l.take(at(59*time.Second), a))

	// The token is there, but the call that waits for it has not woken up yet:
	// a new one goes behind.
	d := join(t, l, at(time.Minute))
	assert.Zero(t, l.take(at(time.Minute), a))
	assert.True(t, first(b))
	assert.False(t, first(c))

	// One in the middle leaves, and the next moves up without a gap.
	l.leave(c)
	assert.False(t, first(d))
	assert.Zero(t, l.take(at(2*time.Minute), b))
	assert.True(t, first(d))
	assert.Equal(t, time.Minute, l.take(at(2*time.Minute), d))

	// So it does after the first one.
	e := join(t, l, at(2*time.Minute))
	l.leave(d)
	assert.True(t, first(e))
	assert.Zero(t, l.take(at(3*time.Minute), e))
	assert.Zero(t, l.queue.Len())
	assert.False(t, l.fullAt(at(4*time.Minute-1)))
	assert.True(t, l.fullAt(at(4*time.Minute)))
	goes(t, l, at(4*time.Minute))
}

func TestLimiter_burst(t *testing.T) {
	l := NewLimiter(time.Minute, 3)
	for range 3 {
		goes(t, l, t0)
	}
	a := join(t, l, t0)
	assert.Equal(t, time.Minute, l.take(t0, a))
	l.leave(a)
	// Two and a half tokens came back, and an idle hour does not save more than three.
	at150 := at(150 * time.Second)
	goes(t, l, at150)
	goes(t, l, at150)
	assert.Equal(t, 30*time.Second, l.take(at150, join(t, l, at150)))

	l = NewLimiter(time.Minute, 3)
	for range 3 {
		goes(t, l, at(time.Hour))
	}
	join(t, l, at(time.Hour))

	// A burst that does not fit into a time is as good as no limit.
	l = NewLimiter(time.Hour, math.MaxInt)
	for range 1000 {
		goes(t, l, t0)
	}
}

func TestLimiter_deadline(t *testing.T) {
	l := NewLimiter(time.Minute, 1)
	goes(t, l, t0)
	refused := func(deadline time.Duration) {
		t.Helper()
		turn, err := l.enter(t0, at(deadline))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.True(t, retrywait.IsPastDeadline(err))
		assert.Nil(t, turn)
	}
	refused(time.Minute)
	assert.Zero(t, l.queue.Len(), "a refused wait takes no place")
	a, err := l.enter(t0, at(time.Minute+1))
	require.NoError(t, err)
	require.NotNil(t, a)
	refused(2 * time.Minute) // behind a
	l.leave(a)
	b, err := l.enter(t0, at(2*time.Minute))
	require.NoError(t, err)
	require.NotNil(t, b)

	// Two of three tokens are there, so the third call waits one refill.
	l = NewLimiter(time.Minute, 3)
	goes(t, l, t0)
	goes(t, l, t0)
	goes(t, l, t0)
	refused(time.Minute)
	// A token that is there is given whatever the deadline.
	turn, err := l.enter(at(time.Minute), at(time.Minute))
	require.NoError(t, err)
	assert.Nil(t, turn)
}

// The rule in full, against a plain model: the calls that stay are served in
// the order they came, each at the first moment the bucket has a token.
func TestLimiter_model(t *testing.T) {
	// No testify in the loop: with -race it took most of the time.
	const every = 10 * time.Second
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // a test
		burst := 1 + r.IntN(4)
		l := NewLimiter(every, burst)
		var served []time.Duration
		// free counts the tokens at now by replaying what was served.
		free := func(now time.Duration) bool {
			tokens, last := time.Duration(burst)*every, time.Duration(0)
			for _, s := range served {
				tokens = min(tokens+s-last, time.Duration(burst)*every) - every
				last = s
			}

			return tokens+now-last >= every
		}
		var waiting []*list.Element
		for now := time.Duration(0); now < 5*time.Minute; now += time.Second {
			for len(waiting) > 0 && free(now) {
				if !first(waiting[0]) || l.take(at(now), waiting[0]) != 0 {
					t.Fatalf("seed %d at %s: the first in the queue does not get the token", seed, now)
				}
				served, waiting = append(served, now), waiting[1:]
			}
			if len(waiting) > 0 && l.take(at(now), waiting[0]) == 0 {
				t.Fatalf("seed %d at %s: a token that is not there yet", seed, now)
			}
			switch r.IntN(8) {
			case 0, 1:
				turn, err := l.enter(at(now), time.Time{})
				if atOnce := len(waiting) == 0 && free(now); err != nil || atOnce != (turn == nil) {
					t.Fatalf("seed %d at %s: at once %t, want %t, error %v", seed, now, turn == nil, atOnce, err)
				}
				if turn == nil {
					served = append(served, now)
				} else {
					waiting = append(waiting, turn)
				}
			case 2:
				if n := len(waiting); n > 0 {
					i := r.IntN(n)
					l.leave(waiting[i])
					waiting = slices.Delete(waiting, i, i+1)
				}
			}
			for i, w := range waiting {
				if first(w) != (i == 0) {
					t.Fatalf("seed %d at %s: place %d in the queue, first %t", seed, now, i, first(w))
				}
			}
		}
	}
}

// startWaits starts n calls one after another and returns the order in which
// they were served and when.
func startWaits(l *Limiter, n int, ctx func(int) context.Context) (order *[]int, when *[]time.Duration) {
	order, when = new([]int), new([]time.Duration)
	start, mu := time.Now(), new(sync.Mutex)
	for i := range n {
		go func() {
			if l.Wait(ctx(i)) != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			*order, *when = append(*order, i), append(*when, time.Since(start))
		}()
		synctest.Wait()
	}

	return order, when
}

func TestLimiter_Wait_inOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n = 200
		order, when := startWaits(NewLimiter(time.Minute, 1), n, func(int) context.Context { return t.Context() })
		time.Sleep(n * time.Minute)
		synctest.Wait()
		require.Len(t, *order, n)
		for i := range n {
			assert.Equal(t, i, (*order)[i])
			assert.Equal(t, time.Duration(i)*time.Minute, (*when)[i])
		}
	})
}

func TestLimiter_Wait_cancelledCostsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		order, when := startWaits(NewLimiter(time.Minute, 1), 7, func(i int) context.Context {
			if i == 1 || i == 3 || i == 4 {
				return ctx
			}

			return t.Context()
		})
		time.Sleep(30 * time.Second)
		cancel(errors.New("gone"))
		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, []int{0, 2, 5, 6}, *order)
		assert.Equal(t, []time.Duration{0, time.Minute, 2 * time.Minute, 3 * time.Minute}, *when)
	})
}

func TestLimiter_Wait_pastDeadlineFailsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter(time.Minute, 1)
		require.NoError(t, l.Wait(t.Context()))
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 59*time.Second)
		defer cancel()
		err := l.Wait(ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NoError(t, ctx.Err())
		assert.Zero(t, time.Since(start))
		require.NoError(t, l.Wait(t.Context()))
		assert.Equal(t, time.Minute, time.Since(start))
	})
}

// A KeyedLimiter has a queue for each key.
func TestKeyedLimiter_Wait_queuePerKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := NewKeyedLimiter(time.Minute, 1, 0)
		start := time.Now()
		var wg sync.WaitGroup
		for _, key := range []string{"a", "b"} {
			for i := range 3 {
				wg.Go(func() {
					assert.NoError(t, k.WaitKey(t.Context(), key))
					assert.Equal(t, time.Duration(i)*time.Minute, time.Since(start), key)
				})
				synctest.Wait()
			}
		}
		wg.Wait()
	})
}

// Many calls at once, a part of them cancelled: nobody hangs, and no more go
// than the limit allows.
func TestLimiter_Wait_manyAtOnce(t *testing.T) {
	const every, burst = time.Millisecond, 5
	l := NewLimiter(every, burst)
	start := time.Now()
	var served, given atomic.Int64
	var wg sync.WaitGroup
	for i := range 400 {
		wg.Go(func() {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if i%2 == 0 {
				time.AfterFunc(time.Duration(i)*time.Millisecond/4, cancel)
			}
			if l.Wait(ctx) == nil {
				served.Add(1)
			} else {
				given.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int64(400), served.Load()+given.Load())
	assert.GreaterOrEqual(t, served.Load(), int64(200))
	assert.LessOrEqual(t, served.Load(), int64(burst+time.Since(start)/every))
	assert.Zero(t, l.queue.Len())
}
