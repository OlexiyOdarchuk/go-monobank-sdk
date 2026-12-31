package inprogress

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A delivery that begins before the waiter has seen the count at 0 is waited
// for too.
func TestCounter_BeginsAtOnceAfterTheLast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Counter
		end := c.Begin()
		done := make(chan error, 1)
		go func() { done <- c.Wait(context.Background(), "pkg") }()
		synctest.Wait()
		// Under one lock: between end and Begin the waiter could rightly see
		// that nothing is counted.
		c.mu.Lock()
		c.endLocked()
		c.n++
		c.mu.Unlock()
		synctest.Wait()
		assert.Empty(t, done)
		end()
		require.NoError(t, <-done)
	})
}

func TestCounter_Error(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c Counter
		defer c.Begin()()
		defer c.Begin()()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err := c.Wait(ctx, "pkg")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.EqualError(t, err, "pkg: deliveries still being processed: 2: context deadline exceeded")
	})
}
