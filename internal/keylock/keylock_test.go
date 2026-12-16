package keylock

import (
	"context"
	"testing"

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
