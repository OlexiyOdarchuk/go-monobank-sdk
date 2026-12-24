package notsent_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

func TestTracker(t *testing.T) {
	report := func(ctx context.Context) { notsent.Report(ctx, "refused") }
	for name, tc := range map[string]struct {
		steps []func(context.Context)
		want  bool
	}{
		"nothing reported":        {nil, false},
		"reported":                {[]func(context.Context){report}, true},
		"reported twice":          {[]func(context.Context){report, report}, true},
		"reached":                 {[]func(context.Context){notsent.Reached}, false},
		"reached, then reported":  {[]func(context.Context){notsent.Reached, report}, false},
		"reported, then reached":  {[]func(context.Context){report, notsent.Reached}, false},
		"reached between reports": {[]func(context.Context){report, notsent.Reached, report}, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, tracker := notsent.Track(t.Context())
			// A caller's timeout does not lose the tracker.
			derived, cancel := context.WithCancel(ctx)
			defer cancel()
			for _, step := range tc.steps {
				step(derived)
			}
			assert.Equal(t, tc.want, tracker.NotSent())
			if tc.want {
				assert.Equal(t, "refused", tracker.Why())
			} else {
				assert.Empty(t, tracker.Why())
			}
		})
	}
}

func TestTracker_perCall(t *testing.T) {
	first, a := notsent.Track(t.Context())
	second, b := notsent.Track(first)
	notsent.Reached(first)
	notsent.Report(second, "refused")
	assert.False(t, a.NotSent())
	assert.True(t, b.NotSent(), "the inner tracker has its own state")
}

func TestWithoutTracker(t *testing.T) {
	assert.NotPanics(t, func() {
		for _, ctx := range []context.Context{t.Context(), nil} {
			notsent.Report(ctx, "refused")
			notsent.Reached(ctx)
		}
	})
}

func TestTracker_concurrent(t *testing.T) {
	ctx, tracker := notsent.Track(t.Context())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { notsent.Report(ctx, "refused") })
		wg.Go(func() { notsent.Reached(ctx) })
		wg.Go(func() { _, _ = tracker.NotSent(), tracker.Why() })
	}
	wg.Wait()
	assert.False(t, tracker.NotSent())
}
