package keylock

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMap_serializesSameKey(t *testing.T) {
	var l Map
	waiting := make(chan string, 1)
	l.OnWait = func(k string) { waiting <- k }

	unlockA, err := l.Lock(context.Background(), "k")
	require.NoError(t, err)

	// A different key does not wait.
	unlockOther, err := l.Lock(context.Background(), "other")
	require.NoError(t, err)
	unlockOther()

	got := make(chan func(), 1)
	go func() {
		u, err := l.Lock(context.Background(), "k")
		assert.NoError(t, err)
		got <- u
	}()
	assert.Equal(t, "k", <-waiting)
	unlockA()
	unlockA() // idempotent
	(<-got)()
	assert.Equal(t, 0, l.Len())
}

func TestMap_cancelledWaiterLeavesNoState(t *testing.T) {
	var l Map
	ctx, cancel := context.WithCancel(context.Background())
	l.OnWait = func(string) { cancel() }

	unlock, err := l.Lock(context.Background(), "k")
	require.NoError(t, err)
	_, err = l.Lock(ctx, "k")
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, l.Len(), "holder still registered")
	unlock()
	assert.Equal(t, 0, l.Len())
}

func TestMap_LockWithin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l Map
		unlock, err := l.LockWithin(t.Context(), "k", 0)
		require.NoError(t, err, "a free key needs no wait")
		for _, limit := range []time.Duration{3 * time.Second, 1, 0, -time.Second} {
			start := time.Now()
			_, err = l.LockWithin(t.Context(), "k", limit)
			require.ErrorIs(t, err, ErrLimit)
			assert.Equal(t, max(limit, 0), time.Since(start))
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err = l.LockWithin(ctx, "k", time.Minute)
		require.ErrorIs(t, err, context.DeadlineExceeded)

		time.AfterFunc(time.Second, unlock)
		again, err := l.LockWithin(t.Context(), "k", 2*time.Second)
		require.NoError(t, err)
		again()
		synctest.Wait() // the first unlock runs on a goroutine of its own
		assert.Zero(t, l.Len())
	})
}
