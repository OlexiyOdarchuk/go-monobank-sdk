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

		// Until 4 s after the arrival, at most 2 s a call.
		ctx := Share(t.Context(), time.Now())
		assert.Equal(t, 2*time.Second, limitOf(ctx, 0, 1500*time.Millisecond))
		assert.Equal(t, 2*time.Second, limitOf(ctx, 0, 1500*time.Millisecond))
		assert.Equal(t, time.Second, limitOf(ctx, 0, 700*time.Millisecond))
		assert.Equal(t, 300*time.Millisecond, limitOf(ctx, 0, 0))
		assert.Equal(t, time.Second, limitOf(ctx, time.Second, 0), "least is more than what is left")
		time.Sleep(time.Second)
		over, done := Begin(ctx, 0)
		defer done()
		assert.ErrorIs(t, over.Err(), context.DeadlineExceeded)

		// Later than that, 2 s of store time.
		ctx = Share(t.Context(), time.Now().Add(-3*time.Second))
		assert.Equal(t, 2*time.Second, limitOf(ctx, 0, 500*time.Millisecond))
		time.Sleep(time.Minute) // not a store call
		assert.Equal(t, 1500*time.Millisecond, limitOf(Share(ctx, time.Now()), 0, time.Second), "Share keeps the limit there is")
		assert.Equal(t, 500*time.Millisecond, limitOf(context.WithoutCancel(ctx), 0, 0))
	})
}

// No arrival time, or one in the future, counts as now.
func TestShare_ArrivalUnknown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, arrived := range []time.Time{{}, time.Now().Add(time.Hour)} {
			ctx := Share(t.Context(), arrived)
			limitOf(ctx, 0, 1500*time.Millisecond)
			limitOf(ctx, 0, 1500*time.Millisecond)
			assert.Equal(t, time.Second, limitOf(ctx, 0, 0))
		}
	})
}

// A deduper that wraps another one with Claim is one call, counted once.
func TestBegin_Nested(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := Share(t.Context(), time.Now().Add(-4*time.Second))
		inner, done := Begin(ctx, 0)
		assert.Equal(t, 2*time.Second, limitOf(inner, 0, 500*time.Millisecond))
		done()
		assert.Equal(t, 1500*time.Millisecond, limitOf(ctx, 0, 0))
	})
}

// Whatever the waits, which end 3 s after the arrival, and the stores take,
// the checks are over within the bank's 5 s, and a last call with at least 1 s
// a second later.
func TestBegin_WithinTheBanksTime(t *testing.T) {
	const step, waits = 250 * time.Millisecond, 3 * time.Second
	call := func(ctx context.Context, least, d time.Duration) {
		ctx, done := Begin(ctx, least)
		defer done()
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
	}
	synctest.Test(t, func(t *testing.T) {
		var worstCheck, worstRecord time.Duration
		for key := time.Duration(0); key <= waits; key += step {
			for claim := time.Duration(0); claim <= Timeout; claim += step {
				for until := time.Duration(0); until <= waits; until += step {
					start := time.Now()
					ctx := Share(t.Context(), start)
					time.Sleep(key)
					call(ctx, 0, claim)
					time.Sleep(until - time.Since(start)) // client-info or a concurrent delivery
					call(ctx, 0, time.Hour)
					worstCheck = max(worstCheck, time.Since(start))
					call(ctx, time.Second, time.Hour)
					worstRecord = max(worstRecord, time.Since(start))
				}
			}
		}
		assert.Equal(t, 5*time.Second, worstCheck)
		assert.Equal(t, 6*time.Second, worstRecord)
	})
}
