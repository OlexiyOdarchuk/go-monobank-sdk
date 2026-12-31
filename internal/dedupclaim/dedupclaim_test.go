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

// A closed limit is replaced, and a call that has it already keeps it.
func TestClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		arrived := time.Now().Add(-4 * time.Second)
		ctx := Share(t.Context(), arrived)
		limitOf(ctx, 0, 1500*time.Millisecond)
		assert.Equal(t, 500*time.Millisecond, limitOf(Share(ctx, arrived), 0, 0))
		Close(ctx)
		assert.Equal(t, 500*time.Millisecond, limitOf(ctx, 0, 0))
		again := Share(ctx, arrived)
		assert.Equal(t, 2*time.Second, limitOf(again, 0, 1500*time.Millisecond))
		assert.Equal(t, 500*time.Millisecond, limitOf(Share(again, arrived), 0, 0))
		Close(t.Context()) // has none
	})
}

// failedClaim is a store whose Claim fails, maybe after it took the key.
type failedClaim struct{ released time.Duration }

func (*failedClaim) Claim(ctx context.Context, _ string) (int, string, error) {
	<-ctx.Done()

	return 0, "token", ctx.Err()
}

func (f *failedClaim) Release(ctx context.Context, _, _ string) error {
	end, _ := ctx.Deadline()
	f.released = time.Until(end)

	return nil
}

// The release of a claim that failed has 2 s of its own, also when the key
// came late and the claim has used up the limit.
func TestClaim_ReleaseHasItsOwnTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &failedClaim{}
		_, _, err := Claim(Share(t.Context(), time.Now().Add(-3*time.Second)), store, "key")
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 2*time.Second, store.released)
	})
}

// Whatever the waits, which end 3 s after the arrival, and the stores take,
// a first check is over 5 s after the arrival, a second one with at least 0.5 s
// by 5.5 s, and a last call with at least 1 s by 6.5 s.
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
		var worstClaim, worstCheck, worstRecord time.Duration
		for key := time.Duration(0); key <= waits; key += step {
			for claim := time.Duration(0); claim <= Timeout; claim += step {
				for until := time.Duration(0); until <= waits; until += step {
					start := time.Now()
					ctx := Share(t.Context(), start)
					time.Sleep(key)
					call(ctx, 0, claim)
					worstClaim = max(worstClaim, time.Since(start))
					time.Sleep(until - time.Since(start)) // client-info or a concurrent delivery
					call(ctx, time.Second/2, time.Hour)
					worstCheck = max(worstCheck, time.Since(start))
					call(ctx, time.Second, time.Hour)
					worstRecord = max(worstRecord, time.Since(start))
				}
			}
		}
		assert.Equal(t, 5*time.Second, worstClaim)
		assert.Equal(t, 5500*time.Millisecond, worstCheck)
		assert.Equal(t, 6500*time.Millisecond, worstRecord)
	})
}
