package monobank

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// K6: a bucket that has not refilled is kept past idleTTL; dropping it
// would give the next caller a full bucket and skip the limit.
func TestKeyedLimiter_keepsBucketUntilRefilled(t *testing.T) {
	klim := NewKeyedLimiter(time.Minute, 1, time.Second)
	klim.Stop() // evictIdle is driven by hand below

	require.NoError(t, klim.WaitKey(context.Background(), "acc"))
	klim.mu.Lock()
	before := klim.limiters["acc"]
	klim.mu.Unlock()
	require.NotNil(t, before)

	klim.evictIdle(time.Now().Add(2500 * time.Millisecond))

	klim.mu.Lock()
	after := klim.limiters["acc"]
	klim.mu.Unlock()
	assert.Same(t, before, after, "bucket with no token yet must not be evicted")

	// Once it has refilled, dropping it changes nothing for the next
	// caller, so it goes.
	klim.evictIdle(time.Now().Add(2 * time.Minute))
	klim.mu.Lock()
	defer klim.mu.Unlock()
	assert.NotContains(t, klim.limiters, "acc")
}

// K6: a caller blocked in Wait keeps its bucket, however long it waits.
func TestKeyedLimiter_keepsBucketWithWaiter(t *testing.T) {
	klim := NewKeyedLimiter(time.Hour, 1, time.Second)
	klim.Stop()

	require.NoError(t, klim.WaitKey(context.Background(), "acc"))
	klim.mu.Lock()
	before := klim.limiters["acc"]
	klim.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- klim.WaitKey(ctx, "acc") }()

	require.Eventually(t, func() bool {
		klim.mu.Lock()
		defer klim.mu.Unlock()

		return klim.limiters["acc"].waiters == 1
	}, 5*time.Second, time.Millisecond)

	// Far enough ahead that the bucket would have refilled: only the
	// waiter keeps it.
	klim.evictIdle(time.Now().Add(2 * time.Hour))
	klim.mu.Lock()
	after := klim.limiters["acc"]
	klim.mu.Unlock()
	assert.Same(t, before, after, "bucket with a waiter must not be evicted")

	cancel()
	assert.True(t, errors.Is(<-done, context.Canceled))
}
