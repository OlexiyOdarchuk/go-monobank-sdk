package retry

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRetryAfter(t *testing.T) {
	tests := map[string]struct {
		header string
		want   time.Duration
	}{
		"missing":       {"", NoHint},
		"seconds":       {"5", 5 * time.Second},
		"zero seconds":  {"0", 0}, // explicit immediate retry
		"negative":      {"-3", NoHint},
		"garbage":       {"soon", NoHint},
		"http-date now": {"Sun, 06 Nov 1994 08:49:37 GMT", 0}, // past → immediate
		"clamped":       {"172800", MaxHint},                  // 48h → 24h ceiling
		// Regression: seconds large enough that secs * time.Second
		// overflows int64. Must still hit the ceiling, not wrap into a
		// negative duration that reads as NoHint.
		"overflow":     {"9227000000", MaxHint},
		"overflow max": {strconv.FormatInt(math.MaxInt64, 10), MaxHint},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			h := http.Header{}
			if tc.header != "" {
				h.Set("Retry-After", tc.header)
			}
			assert.Equal(t, tc.want, ParseHint(h))
		})
	}

	t.Run("corp-api header", func(t *testing.T) {
		h := http.Header{}
		h.Set("x-rate-Limit-retry-after-seconds", "7")
		assert.Equal(t, 7*time.Second, ParseHint(h))
	})

	t.Run("Retry-After wins over corp-api header", func(t *testing.T) {
		h := http.Header{}
		h.Set("Retry-After", "2")
		h.Set("X-Rate-Limit-Retry-After-Seconds", "7")
		assert.Equal(t, 2*time.Second, ParseHint(h))
	})

	t.Run("http-date future", func(t *testing.T) {
		future := time.Now().Add(10 * time.Second).UTC().Format(http.TimeFormat)
		h := http.Header{"Retry-After": []string{future}}
		got := ParseHint(h)
		assert.Greater(t, got, 5*time.Second)
		assert.LessOrEqual(t, got, 10*time.Second)
	})
}

// Regression: equal jitter must never return less than ~half of the
// computed backoff. Full jitter (the previous policy) could return 0
// after a 5xx, turning the retry loop into a tight spin that
// hammered the bank instead of giving it slack.
func TestBackoff_equalJitterHasFloor(t *testing.T) {
	const base = 500 * time.Millisecond
	const maxD = 30 * time.Second
	// Run many samples — random distribution must always land in
	// [d/2, d] for an attempt, clamped at max.
	for i := 0; i < 200; i++ {
		got := Backoff(base, maxD, 2) // d = base << 2 = 2s
		assert.GreaterOrEqual(t, got, time.Second,
			"equal jitter must give at least d/2 (1s), got %s", got)
		assert.LessOrEqual(t, got, 2*time.Second,
			"equal jitter must not exceed d (2s), got %s", got)
	}

	// Smallest delay must respect the absolute floor even when the
	// base is tiny (1ns).
	tiny := Backoff(time.Nanosecond, time.Second, 0)
	assert.GreaterOrEqual(t, tiny, MinPause,
		"backoff must respect the 50ms floor")
}

// дуже великий attempt не повинен переповнювати int64
// і панікувати в jitter.
func TestBackoff_NoOverflow(t *testing.T) {
	// attempt=63 → base<<63 переповнить int64.
	got := Backoff(500*time.Millisecond, 30*time.Second, 63)
	assert.LessOrEqual(t, got, 30*time.Second, "must clamp at max")
	assert.GreaterOrEqual(t, got, time.Duration(0))

	// Без max → повертає base замість overflow.
	got2 := Backoff(time.Second, 0, 70)
	assert.GreaterOrEqual(t, got2, time.Duration(0))
}

func TestRetryPolicy_zeroValueSendsOnce(t *testing.T) {
	var calls atomic.Int32
	err := Policy{}.Run(context.Background(), func() error {
		calls.Add(1)
		return errors.New("nope")
	})
	require.Error(t, err)
	assert.Equal(t, int32(1), calls.Load(), "zero-value policy must not retry")
}

func TestRetryPolicy_retriesTransient(t *testing.T) {
	rp := Policy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond}

	var attempts atomic.Int32
	err := rp.Run(context.Background(), func() error {
		n := attempts.Add(1)
		if n < 3 {
			return &Transient{Cause: errors.New("upstream")}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, int32(3), attempts.Load())
}

func TestRetryPolicy_giveUpAfterMaxAttempts(t *testing.T) {
	rp := Policy{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond}

	down := errors.New("still down")
	var attempts atomic.Int32
	err := rp.Run(context.Background(), func() error {
		attempts.Add(1)
		return &Transient{Cause: down}
	})
	assert.Equal(t, int32(2), attempts.Load())
	assert.Same(t, down, err, "the mark stays inside Run")
}

func TestRetryPolicy_doesNotRetryPermanent(t *testing.T) {
	rp := Policy{MaxAttempts: 5, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond}

	var attempts atomic.Int32
	permanent := errors.New("4xx-ish")
	err := rp.Run(context.Background(), func() error {
		attempts.Add(1)
		return permanent
	})
	assert.ErrorIs(t, err, permanent)
	assert.Equal(t, int32(1), attempts.Load(), "non-transient errors must not retry")
}

func TestRetryPolicy_respectsContext(t *testing.T) {
	rp := Policy{MaxAttempts: 10, BaseDelay: 50 * time.Millisecond, MaxDelay: time.Second}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err := rp.Run(ctx, func() error {
		// NoHint → backoff sleep gives ctx a chance to fire.
		return &Transient{RetryAfter: NoHint, Cause: errors.New("down")}
	})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// A call given up in a pause names both reasons, without the mark.
func TestRun_givenUpWithoutTheMark(t *testing.T) {
	down, stop := errors.New("down"), errors.New("stop")
	p := Policy{MaxAttempts: 3, Sleep: func(context.Context, time.Duration) error { return stop }}
	err := p.Run(t.Context(), func() error { return &Transient{RetryAfter: 2 * time.Second, Cause: down} })
	require.EqualError(t, err, "stop while waiting to retry: down")
	require.ErrorIs(t, err, down)
	require.ErrorIs(t, err, stop)
	var ts *Transient
	assert.NotErrorAs(t, err, &ts)
}

// A Retry-After that cannot be read does not hide corp-api's header.
func TestParseRetryAfter_unparseableFallsBack(t *testing.T) {
	for _, v := range []string{"soon", "-3", "1.5", "-99999999999999999999", "99999999999999999999s"} {
		t.Run(v, func(t *testing.T) {
			h := http.Header{}
			h.Set("Retry-After", v)
			assert.Equal(t, NoHint, ParseHint(h), "no second header")

			h.Set("X-Rate-Limit-Retry-After-Seconds", "7")
			assert.Equal(t, 7*time.Second, ParseHint(h), "with the second header")
		})
	}
}

// Seconds that do not fit in an int are a wait above the cap, not a
// missing header.
func TestParseRetryAfter_outOfRangeIsCapped(t *testing.T) {
	for _, name := range []string{"Retry-After", "X-Rate-Limit-Retry-After-Seconds"} {
		for _, v := range []string{"9223372036854775808", "99999999999999999999", "+99999999999999999999"} {
			t.Run(name+"/"+v, func(t *testing.T) {
				h := http.Header{}
				h.Set(name, v)
				assert.Equal(t, MaxHint, ParseHint(h))
			})
		}
	}

	t.Run("wins over the corp-api header", func(t *testing.T) {
		h := http.Header{}
		h.Set("Retry-After", "99999999999999999999")
		h.Set("X-Rate-Limit-Retry-After-Seconds", "7")
		assert.Equal(t, MaxHint, ParseHint(h))
	})
}

// The pause still ends when the context does.
func TestRetry_sleepHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Sleep(ctx, time.Hour)
	assert.True(t, errors.Is(err, context.Canceled))
}

func TestTransientStatus_Unwrap(t *testing.T) {
	cause := errors.New("root cause")
	e := &Transient{Cause: cause}
	assert.ErrorIs(t, e, cause, "Transient must unwrap to cause")
}

func TestBackoff_baseZeroReturnsZero(t *testing.T) {
	assert.Equal(t, time.Duration(0), Backoff(0, time.Second, 3))
}

func TestBackoff_respectsMax(t *testing.T) {
	// attempt=10 with base=1s would be 1024s; max caps it at 5s.
	got := Backoff(time.Second, 5*time.Second, 10)
	assert.LessOrEqual(t, got, 5*time.Second)
}

// A date is measured from the Date of the same answer: only the bank's clock
// counts then. A Date that says nothing is as none.
func TestParseHint_dateOfTheAnswer(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(d).Format(http.TimeFormat) }
	const hour = time.Hour
	for name, tc := range map[string]struct {
		retryAfter, date string
		want             time.Duration
	}{
		"no Date":                         {at(90 * time.Second), "", 90 * time.Second},
		"same clock":                      {at(90 * time.Second), at(0), 90 * time.Second},
		"bank's clock behind":             {at(-5*time.Minute + 2*time.Second), at(-5 * time.Minute), 2 * time.Second},
		"bank's clock ahead":              {at(5*time.Minute + 2*time.Second), at(5 * time.Minute), 2 * time.Second},
		"past by the bank's clock":        {at(5 * time.Minute), at(6 * time.Minute), 0},
		"the same second":                 {at(5 * time.Minute), at(5 * time.Minute), 0},
		"Date in another form":            {at(time.Minute), now.Add(30 * time.Second).Format(time.ANSIC), 30 * time.Second},
		"unreadable Date":                 {at(time.Minute), "yesterday", time.Minute},
		"Date a day off, still read":      {at(24*hour + time.Minute), at(24 * hour), time.Minute},
		"Date a day back, still read":     {at(-24*hour + time.Minute), at(-24 * hour), time.Minute},
		"Date more than a day ahead":      {at(time.Minute), at(24*hour + time.Second), time.Minute},
		"Date more than a day back":       {at(time.Minute), at(-24*hour - time.Second), time.Minute},
		"Date of the epoch":               {at(time.Minute), "Thu, 01 Jan 1970 00:00:00 GMT", time.Minute},
		"Date of the year 1":              {at(time.Minute), "Mon, 01 Jan 0001 00:00:00 GMT", time.Minute},
		"Date of the year 9999":           {at(time.Minute), "Fri, 31 Dec 9999 23:59:59 GMT", time.Minute},
		"wait over the cap, with Date":    {at(48 * hour), at(-hour), MaxHint},
		"wait over the cap, without Date": {at(48 * hour), "", MaxHint},
		"seconds do not need it":          {"7", at(-hour), 7 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			h := http.Header{"Retry-After": {tc.retryAfter}}
			if tc.date != "" {
				h.Set("Date", tc.date)
			}
			assert.Equal(t, tc.want, parseHint(h, now))
		})
	}
}

// A next attempt that could not be prepared keeps the failure before it.
func TestRun_notPrepared(t *testing.T) {
	down, stop := errors.New("down"), errors.New("stop")
	p := Policy{MaxAttempts: 3, Sleep: func(context.Context, time.Duration) error { return nil }}
	n := 0
	err := p.Run(t.Context(), func() error {
		if n++; n == 2 {
			return NotPrepared(stop)
		}

		return &Transient{RetryAfter: NoHint, Cause: down}
	})
	require.EqualError(t, err, "stop while preparing to retry: down")
	require.ErrorIs(t, err, down)
	require.ErrorIs(t, err, stop)
	assert.Equal(t, stop, p.Run(t.Context(), func() error { return NotPrepared(stop) }), "the first attempt")

	// A wait that failed inside says so itself.
	n = 0
	err = p.Run(t.Context(), func() error {
		if n++; n == 2 {
			return NotPrepared(fmt.Errorf("sign: %w", &Final{Err: stop}))
		}

		return &Transient{RetryAfter: NoHint, Cause: down}
	})
	require.EqualError(t, err, "stop while waiting to retry: down")
}

func FuzzParseHint(f *testing.F) {
	f.Add("0")
	f.Add("30")
	f.Add("Thu, 01 Jan 2026 00:00:00 GMT")
	f.Add("")
	f.Add("not a number")
	f.Add("-5")
	f.Add("99999999999999999999999")

	f.Fuzz(func(t *testing.T, raw string) {
		h := http.Header{}
		h.Set("Retry-After", raw)
		// Property: returns either NoHint (-1) for unparseable
		// inputs, or a non-negative duration. Must not panic on any
		// input.
		got := ParseHint(h)
		if got < 0 && got != NoHint {
			t.Fatalf("ParseHint returned unexpected negative duration %v for %q", got, raw)
		}
	})
}

func TestPolicy_With(t *testing.T) {
	set := Policy{MaxAttempts: 7, BaseDelay: time.Second, MaxDelay: time.Minute}
	for name, tc := range map[string]struct {
		from      Policy
		attempts  int
		base, max time.Duration
		want      Policy
	}{
		"0 is the default":          {set, 0, time.Hour, time.Hour, Default},
		"delays kept":               {set, 2, 0, -1, Policy{MaxAttempts: 2, BaseDelay: time.Second, MaxDelay: time.Minute}},
		"delays set":                {set, 2, 3, 4, Policy{MaxAttempts: 2, BaseDelay: 3, MaxDelay: 4}},
		"no delays before: default": {Policy{}, 2, 0, 0, Policy{MaxAttempts: 2, BaseDelay: 500 * time.Millisecond, MaxDelay: 30 * time.Second}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.from.With(tc.attempts, tc.base, tc.max))
		})
	}
}

// The floor never makes a pause longer than MaxDelay.
func TestPolicy_floorIsCutToMaxDelay(t *testing.T) {
	const maxDelay = 10 * time.Millisecond // below MinPause
	for _, hint := range []time.Duration{NoHint, 0, 5 * time.Millisecond} {
		var pauses []time.Duration
		p := Policy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: maxDelay, Sleep: func(_ context.Context, d time.Duration) error {
			pauses = append(pauses, d)

			return nil
		}}
		require.Error(t, p.Run(t.Context(), func() error { return &Transient{RetryAfter: hint, Cause: errors.New("x")} }))
		assert.Equal(t, []time.Duration{maxDelay, maxDelay}, pauses, "hint %s", hint)
	}
}
