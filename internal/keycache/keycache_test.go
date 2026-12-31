package keycache

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type key struct{ id string }

func TestCache_zeroValueEmpty(t *testing.T) {
	var c Cache[key]
	assert.Nil(t, c.Get())
}

func TestCache_nilKeyIsAnError(t *testing.T) {
	var c Cache[key]
	err := c.Warm(context.Background(), func(context.Context) (*key, error) { return nil, nil })
	require.ErrorIs(t, err, ErrNoKey)
	assert.Nil(t, c.Get())
}

func TestCache_warmIgnoresThrottleAndIsNoopWhenLoaded(t *testing.T) {
	now := time.Unix(1000, 0)
	c := Cache[key]{Now: func() time.Time { return now }}
	var calls atomic.Int32
	failing := func(context.Context) (*key, error) {
		calls.Add(1)

		return nil, errors.New("down")
	}
	ok := func(context.Context) (*key, error) {
		calls.Add(1)

		return &key{"a"}, nil
	}

	require.Error(t, c.Warm(context.Background(), failing))
	// Inside the failure backoff a throttled refresh does nothing...
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), time.Now(), ok), ErrThrottled)
	assert.Equal(t, int32(1), calls.Load())
	// ...but an explicit Warm still fetches.
	require.NoError(t, c.Warm(context.Background(), ok))
	assert.Equal(t, int32(2), calls.Load())
	assert.Equal(t, "a", c.Get().id)

	require.NoError(t, c.Warm(context.Background(), ok))
	assert.Equal(t, int32(2), calls.Load(), "Warm is a no-op once loaded")
}

func TestCache_waiterStopsOnOwnContext(t *testing.T) {
	var c Cache[key]
	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.OnWait = cancel // cancel as soon as the caller starts waiting
	err := c.Warm(ctx, func(context.Context) (*key, error) {
		<-release

		return &key{"a"}, nil
	})
	assert.ErrorIs(t, err, context.Canceled)
}

// slowFetch returns a key after d, whatever its ctx says.
func slowFetch(calls *atomic.Int32, d time.Duration) Fetcher[key] {
	return func(context.Context) (*key, error) {
		calls.Add(1)
		time.Sleep(d)

		return &key{"slow"}, nil
	}
}

// The bank waits 5 s for the answer and repeats a delivery after 60 s: a
// request gives up on a slow fetch early, and the fetch still serves the
// next one.
func TestCache_slowFetchServesTheNextRequest(t *testing.T) {
	for name, ask := range map[string]func(*Cache[key], Fetcher[key]) error{
		"Load": func(c *Cache[key], f Fetcher[key]) error {
			_, err := c.Load(context.Background(), time.Now(), f)
			return err
		},
		"Refresh": func(c *Cache[key], f Fetcher[key]) error { return c.Refresh(context.Background(), 0, time.Now(), f) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var c Cache[key]
				var calls atomic.Int32
				fetch := slowFetch(&calls, 7*time.Second)
				start := time.Now()
				require.ErrorIs(t, ask(&c, fetch), context.DeadlineExceeded)
				assert.Equal(t, 3*time.Second, time.Since(start), "within the bank's 5 s")
				require.ErrorIs(t, ask(&c, fetch), context.DeadlineExceeded, "joined the same fetch")
				assert.Equal(t, 6*time.Second, time.Since(start))
				require.NoError(t, ask(&c, fetch))
				assert.Equal(t, 7*time.Second, time.Since(start))
				assert.Equal(t, "slow", c.Get().id)
				assert.Equal(t, int32(1), calls.Load())
			})
		})
	}
}

// Nobody has to wait for the fetch any more for its key to be kept, and the
// pause before the next one counts from its end.
func TestCache_slowFetchFinishesAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Cache[key]
		var calls atomic.Int32
		fetch := slowFetch(&calls, 44*time.Second)
		require.ErrorIs(t, c.Warm(context.Background(), fetch), context.DeadlineExceeded)
		time.Sleep(35 * time.Second)
		require.NotNil(t, c.Get())
		time.Sleep(28 * time.Second)
		require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), time.Now(), fetch), ErrThrottled)
		time.Sleep(time.Second)
		require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), time.Now(), fetch), context.DeadlineExceeded)
		assert.Equal(t, int32(2), calls.Load())
		time.Sleep(time.Minute)
	})
}

// A provider that ignores its ctx is given up after 45 s: its result is
// dropped and the next fetch may start 5 s later.
func TestCache_fetchHasItsOwnLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Cache[key]
		var calls atomic.Int32
		_, err := c.Load(context.Background(), time.Now(), slowFetch(&calls, 70*time.Second))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		time.Sleep(42 * time.Second) // 45 s
		synctest.Wait()
		_, err = c.Load(context.Background(), time.Now(), slowFetch(&calls, 0))
		require.ErrorIs(t, err, ErrBackoff)
		time.Sleep(5*time.Second - time.Nanosecond)
		_, err = c.Load(context.Background(), time.Now(), slowFetch(&calls, 0))
		require.ErrorIs(t, err, ErrBackoff)
		time.Sleep(21 * time.Second) // the old call has returned
		synctest.Wait()
		assert.Nil(t, c.Get(), "a result after the limit is not cached")
		_, err = c.Load(context.Background(), time.Now(), slowFetch(&calls, 0))
		require.NoError(t, err)
		assert.Equal(t, int32(2), calls.Load())
	})
}

// The spec has the bank repeat after 60 s, so a changed key is taken up by
// then at the latest.
func TestCache_pauses(t *testing.T) {
	assert.Equal(t, 30*time.Second, RefreshInterval)
	assert.Equal(t, 5*time.Second, FailureBackoff)
}

func TestCache_refreshThrottleAndJoin(t *testing.T) {
	now := time.Unix(1000, 0)
	c := Cache[key]{Now: func() time.Time { return now }}
	var calls atomic.Int32
	release := make(chan struct{})
	slow := func(context.Context) (*key, error) {
		calls.Add(1)
		<-release

		return &key{"b"}, nil
	}

	waiting := make(chan struct{}, 2)
	c.OnWait = func() { waiting <- struct{}{} }
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- c.Refresh(context.Background(), 0, time.Now(), slow) }()
	}
	<-waiting
	<-waiting
	close(release)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, int32(1), calls.Load(), "the second caller joined the first fetch")
	assert.Equal(t, "b", c.Get().id)

	require.NoError(t, c.Refresh(context.Background(), 0, time.Now(), slow), "fetched after mark 0")
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), time.Now(), slow), ErrThrottled)
	assert.Equal(t, int32(1), calls.Load(), "throttled right after a success")
	now = now.Add(RefreshInterval)
	c.OnWait = nil
	require.NoError(t, c.Refresh(context.Background(), c.Mark(), time.Now(), func(context.Context) (*key, error) {
		calls.Add(1)

		return &key{"c"}, nil
	}))
	assert.Equal(t, int32(2), calls.Load())
	assert.Equal(t, "c", c.Get().id)
}

// A provider that ignores ctx and never returns leaves a goroutine
// behind per timed-out call; the cache stops calling it at the cap and
// resumes once a hung call returns.
func TestCache_hungProviderCallsAreCapped(t *testing.T) {
	now := time.Unix(1000, 0)
	c := Cache[key]{Now: func() time.Time { return now }, FetchLimit: 5 * time.Millisecond}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var calls atomic.Int32
	hung := func(context.Context) (*key, error) {
		calls.Add(1)
		<-release // ignores ctx on purpose

		return &key{"late"}, nil
	}

	for i := range MaxHungFetches + 3 {
		err := c.Refresh(context.Background(), c.Mark(), time.Now(), hung)
		if i < MaxHungFetches {
			require.ErrorIs(t, err, context.DeadlineExceeded)
		} else {
			require.ErrorIs(t, err, ErrTooManyHung)
		}
		now = now.Add(FailureBackoff)
	}
	assert.Equal(t, int32(MaxHungFetches), calls.Load(), "no provider call at the cap")

	// A failure at the cap opens the normal failure backoff.
	now = now.Add(-time.Millisecond)
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), time.Now(), hung), ErrThrottled)
	assert.Equal(t, int32(MaxHungFetches), calls.Load())
	now = now.Add(time.Millisecond)

	returned := make(chan struct{}, 1)
	c.OnHungReturn = func() { returned <- struct{}{} }
	release <- struct{}{}
	<-returned
	require.NoError(t, c.Refresh(context.Background(), c.Mark(), time.Now(), func(context.Context) (*key, error) {
		calls.Add(1)

		return &key{"fresh"}, nil
	}))
	assert.Equal(t, int32(MaxHungFetches+1), calls.Load(), "fetching resumed")
	assert.Equal(t, "fresh", c.Get().id)
}

func TestCache_load(t *testing.T) {
	now := time.Unix(1000, 0)
	c := Cache[key]{Now: func() time.Time { return now }}
	var calls atomic.Int32
	failing := func(context.Context) (*key, error) {
		calls.Add(1)

		return nil, errors.New("down")
	}
	ok := func(context.Context) (*key, error) {
		calls.Add(1)

		return &key{"a"}, nil
	}

	_, err := c.Load(context.Background(), time.Now(), failing)
	require.Error(t, err)
	_, err = c.Load(context.Background(), time.Now(), ok)
	require.ErrorIs(t, err, ErrBackoff)
	assert.Equal(t, int32(1), calls.Load())

	now = now.Add(FailureBackoff)
	v, err := c.Load(context.Background(), time.Now(), ok)
	require.NoError(t, err)
	assert.Equal(t, "a", v.id)
	v, err = c.Load(context.Background(), time.Now(), failing)
	require.NoError(t, err, "cached key returned without fetching")
	assert.Equal(t, "a", v.id)
	assert.Equal(t, int32(2), calls.Load())

	// The load opened the refresh window.
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), time.Now(), ok), ErrThrottled)
	assert.Equal(t, int32(2), calls.Load())
}

// Refresh is relative to the caller's mark: a key fetched after it is
// enough, joining a fetch that started before it is not.
func TestCache_refreshRelativeToMark(t *testing.T) {
	now := time.Unix(1000, 0)
	c := Cache[key]{Now: func() time.Time { return now }}
	var calls atomic.Int32
	release := make(chan struct{})
	slow := func(context.Context) (*key, error) {
		calls.Add(1)
		<-release

		return &key{"b"}, nil
	}
	require.NoError(t, c.Warm(context.Background(), func(context.Context) (*key, error) { return &key{"a"}, nil }))
	now = now.Add(RefreshInterval)

	// A fetch starts before the second caller arrives.
	waiting := make(chan struct{}, 2)
	c.OnWait = func() { waiting <- struct{}{} }
	early := c.Mark()
	first := make(chan error, 1)
	go func() { first <- c.Refresh(context.Background(), early, time.Now(), slow) }()
	<-waiting
	late := c.Mark()
	second := make(chan error, 1)
	go func() { second <- c.Refresh(context.Background(), late, time.Now(), slow) }()
	<-waiting
	close(release)
	require.NoError(t, <-first)
	require.ErrorIs(t, <-second, ErrThrottled, "joined a fetch that started before its mark")
	assert.Equal(t, "b", c.Get().id, "the newest key is cached either way")
	assert.Equal(t, int32(1), calls.Load())

	// Within the throttle, a caller that arrived before the fetch has a
	// key recent enough without fetching.
	c.OnWait = nil
	require.NoError(t, c.Refresh(context.Background(), early, time.Now(), slow))
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), time.Now(), slow), ErrThrottled)
	assert.Equal(t, int32(1), calls.Load())
}

func TestCache_loadJoinsAndStopsOnOwnContext(t *testing.T) {
	var c Cache[key]
	release := make(chan struct{})
	slow := func(context.Context) (*key, error) {
		<-release

		return &key{"a"}, nil
	}
	waiting := make(chan struct{}, 2)
	c.OnWait = func() { waiting <- struct{}{} }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := c.Load(ctx, time.Now(), slow)
		first <- err
	}()
	<-waiting
	second := make(chan error, 1)
	go func() {
		_, err := c.Load(context.Background(), time.Now(), slow)
		second <- err
	}()
	<-waiting
	cancel()
	require.ErrorIs(t, <-first, context.Canceled)
	close(release)
	require.NoError(t, <-second, "the fetch outlived the caller that started it")
}

// deadlineOf returns a fetcher that records the deadline of the ctx it
// is called with.
func deadlineOf(got chan<- time.Time) Fetcher[key] {
	return func(ctx context.Context) (*key, error) {
		d, ok := ctx.Deadline()
		if !ok {
			d = time.Time{}
		}
		got <- d

		return &key{"a"}, nil
	}
}

// The bank repeats a delivery 60 s after the first, or a little sooner by our
// clock. A fetch that hangs must be given up, and the pause after it over, by
// then: otherwise it costs the repeat too.
func TestLimits_aHungFetchCostsOneDelivery(t *testing.T) {
	assert.LessOrEqual(t, FetchLimit+FailureBackoff, 60*time.Second-2*RequestWait)
	assert.Less(t, RefreshInterval, 60*time.Second)
}

func TestCache_fetchBounds(t *testing.T) {
	for name, tt := range map[string]struct {
		callerHas time.Duration
		warm      bool
		want      time.Duration
	}{
		"request":                       {0, false, 45 * time.Second},
		"request with a long deadline":  {time.Hour, false, 45 * time.Second},
		"Warm":                          {0, true, 45 * time.Second},
		"Warm with a short deadline":    {42 * time.Second, true, 45 * time.Second},
		"Warm with a deadline over 45s": {2 * time.Minute, true, 2 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				if tt.callerHas > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tt.callerHas)
					defer cancel()
				}
				var c Cache[key]
				got := make(chan time.Time, 1)
				start := time.Now()
				if tt.warm {
					require.NoError(t, c.Warm(ctx, deadlineOf(got)))
				} else {
					_, err := c.Load(ctx, time.Now(), deadlineOf(got))
					require.NoError(t, err)
				}
				assert.Equal(t, tt.want, (<-got).Sub(start))
			})
		})
	}
}

// Warm itself waits until the caller's deadline, or 10 s without one.
func TestCache_warmWaits(t *testing.T) {
	for own, want := range map[time.Duration]time.Duration{0: 10 * time.Second, 42 * time.Second: 42 * time.Second} {
		synctest.Test(t, func(t *testing.T) {
			ctx := context.Background()
			if own > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, own)
				defer cancel()
			}
			var c Cache[key]
			var calls atomic.Int32
			start := time.Now()
			require.ErrorIs(t, c.Warm(ctx, slowFetch(&calls, 50*time.Second)), context.DeadlineExceeded)
			assert.Equal(t, want, time.Since(start))
			time.Sleep(time.Minute)
		})
	}
}

// A request that joins a fetch started by Warm stops waiting after
// the request bound, while Warm keeps waiting for the result.
func TestCache_requestJoiningWarmIsBounded(t *testing.T) {
	c := Cache[key]{Wait: 20 * time.Millisecond}
	release := make(chan struct{})
	waiting := make(chan struct{}, 2)
	c.OnWait = func() { waiting <- struct{}{} }
	slow := func(context.Context) (*key, error) {
		<-release

		return &key{"a"}, nil
	}

	warmed := make(chan error, 1)
	go func() { warmed <- c.Warm(context.Background(), slow) }()
	<-waiting

	_, err := c.Load(context.Background(), time.Now(), slow)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the request gave up at its own bound")
	select {
	case err := <-warmed:
		t.Fatalf("Warm returned early: %v", err)
	default:
	}

	close(release)
	require.NoError(t, <-warmed)
	assert.Equal(t, "a", c.Get().id)
}

// A load and a refresh of one request share the time since it arrived; the
// fetch goes on without it.
func TestCache_waitCountsFromArrival(t *testing.T) {
	for name, wait := range map[string]func(c *Cache[key], arrived time.Time, f Fetcher[key]) error{
		"Load": func(c *Cache[key], arrived time.Time, f Fetcher[key]) error {
			_, err := c.Load(context.Background(), arrived, f)

			return err
		},
		"Refresh": func(c *Cache[key], arrived time.Time, f Fetcher[key]) error {
			return c.Refresh(context.Background(), 0, arrived, f)
		},
	} {
		for _, age := range []time.Duration{0, 2 * time.Second, RequestWait, time.Minute} {
			t.Run(name+" "+age.String(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var c Cache[key]
					start := time.Now()
					err := wait(&c, start.Add(-age), func(context.Context) (*key, error) {
						time.Sleep(10 * time.Second)

						return new(key), nil
					})
					require.ErrorIs(t, err, context.DeadlineExceeded)
					assert.Equal(t, max(RequestWait-age, 1), time.Since(start))
					time.Sleep(10 * time.Second)
					synctest.Wait()
					assert.NotNil(t, c.Get())
				})
			})
		}
	}
}
