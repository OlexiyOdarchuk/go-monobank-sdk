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
	require.NoError(t, c.Refresh(context.Background(), ok))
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
	c := Cache[key]{Timeout: 10 * time.Millisecond}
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
		go func() { errs <- c.Refresh(context.Background(), slow) }()
	}
	<-waiting
	<-waiting
	close(release)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, int32(1), calls.Load(), "the second caller joined the first fetch")
	assert.Equal(t, "b", c.Get().id)

	require.NoError(t, c.Refresh(context.Background(), slow))
	assert.Equal(t, int32(1), calls.Load(), "throttled right after a success")
	now = now.Add(RefreshInterval)
	c.OnWait = nil
	require.NoError(t, c.Refresh(context.Background(), func(context.Context) (*key, error) {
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
		err := c.Refresh(context.Background(), hung)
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
	require.NoError(t, c.Refresh(context.Background(), hung), "throttled")
	assert.Equal(t, int32(MaxHungFetches), calls.Load())
	now = now.Add(time.Millisecond)

	returned := make(chan struct{}, 1)
	c.OnHungReturn = func() { returned <- struct{}{} }
	release <- struct{}{}
	<-returned
	require.NoError(t, c.Refresh(context.Background(), func(context.Context) (*key, error) {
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
	require.NoError(t, c.Refresh(context.Background(), ok))
	assert.Equal(t, int32(2), calls.Load())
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
