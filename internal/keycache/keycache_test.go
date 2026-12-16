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
