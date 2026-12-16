package keycache

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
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
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), ok), ErrThrottled)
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

func TestCache_lateResultDiscarded(t *testing.T) {
	c := Cache[key]{WarmTimeout: 10 * time.Millisecond}
	release := make(chan struct{})
	returned := make(chan struct{})
	err := c.Warm(context.Background(), func(context.Context) (*key, error) {
		defer close(returned)
		<-release

		return &key{"late"}, nil
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	close(release)
	<-returned
	assert.Nil(t, c.Get(), "a result after the timeout is not cached")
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
		go func() { errs <- c.Refresh(context.Background(), 0, slow) }()
	}
	<-waiting
	<-waiting
	close(release)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, int32(1), calls.Load(), "the second caller joined the first fetch")
	assert.Equal(t, "b", c.Get().id)

	require.NoError(t, c.Refresh(context.Background(), 0, slow), "fetched after mark 0")
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), slow), ErrThrottled)
	assert.Equal(t, int32(1), calls.Load(), "throttled right after a success")
	now = now.Add(RefreshInterval)
	c.OnWait = nil
	require.NoError(t, c.Refresh(context.Background(), c.Mark(), func(context.Context) (*key, error) {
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
	c := Cache[key]{Now: func() time.Time { return now }, Timeout: 5 * time.Millisecond}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var calls atomic.Int32
	hung := func(context.Context) (*key, error) {
		calls.Add(1)
		<-release // ignores ctx on purpose

		return &key{"late"}, nil
	}

	for i := range MaxHungFetches + 3 {
		err := c.Refresh(context.Background(), c.Mark(), hung)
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
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), hung), ErrThrottled)
	assert.Equal(t, int32(MaxHungFetches), calls.Load())
	now = now.Add(time.Millisecond)

	returned := make(chan struct{}, 1)
	c.OnHungReturn = func() { returned <- struct{}{} }
	release <- struct{}{}
	<-returned
	require.NoError(t, c.Refresh(context.Background(), c.Mark(), func(context.Context) (*key, error) {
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

	_, err := c.Load(context.Background(), failing)
	require.Error(t, err)
	_, err = c.Load(context.Background(), ok)
	require.ErrorIs(t, err, ErrBackoff)
	assert.Equal(t, int32(1), calls.Load())

	now = now.Add(FailureBackoff)
	v, err := c.Load(context.Background(), ok)
	require.NoError(t, err)
	assert.Equal(t, "a", v.id)
	v, err = c.Load(context.Background(), failing)
	require.NoError(t, err, "cached key returned without fetching")
	assert.Equal(t, "a", v.id)
	assert.Equal(t, int32(2), calls.Load())

	// The load opened the refresh window.
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), ok), ErrThrottled)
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
	go func() { first <- c.Refresh(context.Background(), early, slow) }()
	<-waiting
	late := c.Mark()
	second := make(chan error, 1)
	go func() { second <- c.Refresh(context.Background(), late, slow) }()
	<-waiting
	close(release)
	require.NoError(t, <-first)
	require.ErrorIs(t, <-second, ErrThrottled, "joined a fetch that started before its mark")
	assert.Equal(t, "b", c.Get().id, "the newest key is cached either way")
	assert.Equal(t, int32(1), calls.Load())

	// Within the throttle, a caller that arrived before the fetch has a
	// key recent enough without fetching.
	c.OnWait = nil
	require.NoError(t, c.Refresh(context.Background(), early, slow))
	require.ErrorIs(t, c.Refresh(context.Background(), c.Mark(), slow), ErrThrottled)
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
		_, err := c.Load(ctx, slow)
		first <- err
	}()
	<-waiting
	second := make(chan error, 1)
	go func() {
		_, err := c.Load(context.Background(), slow)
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

func TestCache_fetchBounds(t *testing.T) {
	got := make(chan time.Time, 1)

	t.Run("Warm uses the caller's deadline", func(t *testing.T) {
		var c Cache[key]
		want := time.Now().Add(42 * time.Second)
		ctx, cancel := context.WithDeadline(context.Background(), want)
		defer cancel()
		require.NoError(t, c.Warm(ctx, deadlineOf(got)))
		assert.True(t, want.Equal(<-got))
	})

	t.Run("Warm without a deadline uses DefaultWarmTimeout", func(t *testing.T) {
		var c Cache[key]
		before := time.Now()
		require.NoError(t, c.Warm(context.Background(), deadlineOf(got)))
		d := <-got
		assert.False(t, d.Before(before.Add(DefaultWarmTimeout)))
		assert.False(t, d.After(time.Now().Add(DefaultWarmTimeout)))
	})

	t.Run("request path uses FetchTimeout even with a longer ctx", func(t *testing.T) {
		var c Cache[key]
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		before := time.Now()
		_, err := c.Load(ctx, deadlineOf(got))
		require.NoError(t, err)
		d := <-got
		assert.False(t, d.Before(before.Add(FetchTimeout)))
		assert.False(t, d.After(time.Now().Add(FetchTimeout)))
	})
}

// A request that joins a fetch started by Warm stops waiting after
// the request bound, while Warm keeps waiting for the result.
func TestCache_requestJoiningWarmIsBounded(t *testing.T) {
	c := Cache[key]{Timeout: 20 * time.Millisecond}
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

	_, err := c.Load(context.Background(), slow)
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
