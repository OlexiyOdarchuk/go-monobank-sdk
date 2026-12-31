package relay

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relayseal"
)

// slowRecord is a store whose Has waits until release is closed.
type slowRecord struct{ entered, release chan struct{} }

func (s slowRecord) Has(context.Context, string) (bool, error) {
	s.entered <- struct{}{}
	<-s.release

	return false, nil
}
func (slowRecord) Add(context.Context, string) error { return nil }

// The bank hangs up 5 s after it sent the event, so a delivery waits for
// another one of the same event until 3 s after it arrived, not until its
// context ends.
func TestForward_WaitForTheSameEventEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		record := slowRecord{make(chan struct{}, 1), make(chan struct{})}
		log := &attemptLog{answer: answerWith(ok200)}
		r, err := New(Options{Targets: []Target{{URL: "https://a.example/"}}, AnyAccount: true, Record: record})
		require.NoError(t, err)
		r.send = log.send
		body := stmt("acc", "tx", 1)
		first := make(chan error, 1)
		go func() { first <- r.Forward(t.Context(), delivery(t, body)) }()
		<-record.entered

		for name, tt := range map[string]struct{ age, want time.Duration }{
			"just arrived":   {0, 3 * time.Second},
			"waited before":  {2 * time.Second, time.Second},
			"past the limit": {4 * time.Second, 0},
			"in the future":  {-2 * time.Second, 3 * time.Second},
		} {
			d := delivery(t, body)
			d.Arrived = d.Arrived.Add(-tt.age)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			start := time.Now()
			err := r.Forward(ctx, d)
			cancel()
			assert.Equal(t, tt.want, time.Since(start), name)
			_, temporary := err.(*relayseal.Temporary) //nolint:errorlint // the type itself
			assert.True(t, temporary, "%s: the handler answers 503: %v", name, err)
		}
		// Without an arrival time the wait starts now.
		d := delivery(t, body)
		d.Arrived = time.Time{}
		start := time.Now()
		require.Error(t, r.Forward(t.Context(), d))
		assert.Equal(t, 3*time.Second, time.Since(start))

		close(record.release)
		require.NoError(t, <-first)
		// A free key is taken, however late the delivery is.
		late := delivery(t, body)
		late.Arrived = late.Arrived.Add(-time.Minute)
		require.NoError(t, r.Forward(t.Context(), late))
		require.NoError(t, r.Shutdown(t.Context()))
		assert.Equal(t, 1, log.count())
	})
}

// hangingRecord is a store whose Has returns when its context ends.
type hangingRecord struct{ hang bool }

func (h *hangingRecord) Has(ctx context.Context, _ string) (bool, error) {
	if h.hang {
		<-ctx.Done()
	}

	return false, ctx.Err()
}
func (*hangingRecord) Add(context.Context, string) error { return nil }

func TestForward_RecordThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		record := &hangingRecord{hang: true}
		log := &attemptLog{answer: answerWith(ok200)}
		r, err := New(Options{Targets: []Target{{URL: "https://a.example/"}}, AnyAccount: true, Record: record})
		require.NoError(t, err)
		r.send = log.send
		body := stmt("acc", "tx", 1)

		start := time.Now()
		err = r.Forward(t.Context(), delivery(t, body))
		assert.Equal(t, 2*time.Second, time.Since(start))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		_, temporary := err.(*relayseal.Temporary) //nolint:errorlint // the type itself
		assert.True(t, temporary, "the handler answers 503: %v", err)

		record.hang = false
		require.NoError(t, r.Forward(t.Context(), delivery(t, body)))
		require.NoError(t, r.Shutdown(t.Context()))
		assert.Equal(t, 1, log.count())
	})
}
