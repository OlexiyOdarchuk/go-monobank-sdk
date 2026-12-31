package dedupclaim

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
)

// limitOf makes a store call that takes d and returns the time it was given.
func limitOf(ctx context.Context, least, d time.Duration) time.Duration {
	ctx, done := Begin(ctx, least)
	defer done()
	end, _ := ctx.Deadline()
	limit := time.Until(end)
	time.Sleep(d)

	return limit
}

func TestBegin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		alone := t.Context()
		assert.Equal(t, 2*time.Second, limitOf(alone, 0, time.Second))
		assert.Equal(t, 2*time.Second, limitOf(alone, 0, time.Second), "without Share a call has its own limit")

		ctx := Share(t.Context())
		assert.Equal(t, 2*time.Second, limitOf(ctx, 0, 500*time.Millisecond))
		time.Sleep(time.Minute) // not a store call
		assert.Equal(t, 1500*time.Millisecond, limitOf(Share(ctx), 0, time.Second), "Share keeps the limit there is")
		assert.Equal(t, time.Second, limitOf(ctx, time.Second, 0), "least is more than what is left")
		assert.Equal(t, 500*time.Millisecond, limitOf(context.WithoutCancel(ctx), 0, 3*time.Second))

		over, done := Begin(ctx, 0)
		defer done()
		assert.ErrorIs(t, over.Err(), context.DeadlineExceeded)
	})
}

// A deduper that wraps another one with Claim is one call, counted once.
func TestBegin_Nested(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := Share(t.Context())
		inner, done := Begin(ctx, 0)
		assert.Equal(t, 2*time.Second, limitOf(inner, 0, 500*time.Millisecond))
		done()
		assert.Equal(t, 1500*time.Millisecond, limitOf(ctx, 0, 0))
	})
}
