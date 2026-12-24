package notsent_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

var errRefused = errors.New("refused by the client")

// valueError has a comparable type; whether its value is depends on v.
type valueError struct{ v any }

func (valueError) Error() string { return "value" }

// sliceError has a type that is not comparable.
type sliceError []int

func (sliceError) Error() string { return "slice" }

// isAnything claims to be every error.
type isAnything struct{ cause error }

func (*isAnything) Error() string   { return "anything" }
func (*isAnything) Is(error) bool   { return true }
func (e *isAnything) Unwrap() error { return e.cause }

func TestTracker(t *testing.T) {
	report := func(ctx context.Context) { notsent.Report(ctx, errRefused, "refused") }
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
			why, ok := tracker.NotSent(errRefused)
			assert.Equal(t, tc.want, ok)
			if tc.want {
				assert.Equal(t, "refused", why)
			} else {
				assert.Empty(t, why)
			}
		})
	}
}

func TestTracker_perCall(t *testing.T) {
	first, a := notsent.Track(t.Context())
	second, b := notsent.Track(first)
	notsent.Reached(first)
	notsent.Report(second, errRefused, "refused")
	_, ok := a.NotSent(errRefused)
	assert.False(t, ok)
	_, ok = b.NotSent(errRefused)
	assert.True(t, ok, "the inner tracker has its own state")
}

func TestWithoutTracker(t *testing.T) {
	assert.NotPanics(t, func() {
		for _, ctx := range []context.Context{t.Context(), nil} {
			notsent.Report(ctx, errRefused, "refused")
			notsent.Reached(ctx)
		}
	})
}

func TestTracker_concurrent(t *testing.T) {
	ctx, tracker := notsent.Track(t.Context())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { notsent.Report(ctx, errRefused, "refused") })
		wg.Go(func() { notsent.Reached(ctx) })
		wg.Go(func() { _, _ = tracker.NotSent(errRefused) })
	}
	wg.Wait()
	_, ok := tracker.NotSent(errRefused)
	assert.False(t, ok)
}

// A report counts for the error it was made with, and what wraps that.
func TestTracker_error(t *testing.T) {
	other := errors.New("refused by the client") // the same text only
	joined := errors.Join(errRefused, other)
	for name, tc := range map[string]struct {
		reported, returned error
		want               bool
	}{
		"the same":                         {errRefused, errRefused, true},
		"wrapped":                          {errRefused, fmt.Errorf("a: %w", errRefused), true},
		"another":                          {errRefused, other, false},
		"text only":                        {errRefused, fmt.Errorf("a: %v", errRefused), false}, //nolint:errorlint // on purpose
		"wrapped twice":                    {errRefused, fmt.Errorf("a: %w", fmt.Errorf("b: %w", errRefused)), true},
		"joined":                           {errRefused, errors.Join(errRefused, other), false},
		"joined alone":                     {errRefused, errors.Join(errRefused), false},
		"join itself reported":             {joined, fmt.Errorf("a: %w", joined), true},
		"wrapped with another":             {errRefused, fmt.Errorf("%w: %w", errRefused, other), false},
		"below a join":                     {errRefused, fmt.Errorf("a: %w", errors.Join(errRefused, other)), false},
		"an Is method":                     {errRefused, &isAnything{}, false},
		"below an Is method":               {errRefused, &isAnything{errRefused}, true},
		"equal values":                     {valueError{1}, valueError{1}, true},
		"other values":                     {valueError{1}, valueError{2}, false},
		"a value that cannot be compared":  {valueError{[]int{1}}, valueError{[]int{1}}, false},
		"only the returned one cannot be":  {valueError{1}, valueError{[]int{1}}, false},
		"a type that cannot be compared":   {sliceError{1}, sliceError{1}, false},
		"wrapped, a type that cannot be":   {sliceError{1}, fmt.Errorf("a: %w", sliceError{1}), false},
		"past one that cannot be compared": {errRefused, fmt.Errorf("a: %w", valueError{[]int{1}}), false},
		"what it wraps":                    {fmt.Errorf("a: %w", errRefused), errRefused, false},
		"none returned":                    {errRefused, nil, false},
		"none at all":                      {nil, nil, false},
		"none reported":                    {nil, errRefused, false},
		"the same end of time":             {context.DeadlineExceeded, context.DeadlineExceeded, true},
	} {
		ctx, tracker := notsent.Track(t.Context())
		notsent.Report(ctx, tc.reported, "refused")
		_, ok := tracker.NotSent(tc.returned)
		assert.Equal(t, tc.want, ok, name)
	}

	ctx, tracker := notsent.Track(t.Context())
	notsent.Report(ctx, errRefused, "first")
	notsent.Report(ctx, other, "second")
	why, ok := tracker.NotSent(other)
	assert.True(t, ok)
	assert.Equal(t, "second", why)
	_, ok = tracker.NotSent(errRefused)
	assert.False(t, ok, "only the last report is kept")
}

func TestRefusal(t *testing.T) {
	for status, want := range map[int]bool{
		0: false, 200: false, 302: false, 399: false,
		400: true, 401: true, 403: true, 404: true, 407: true, 409: true, 428: true, 430: true, 499: true,
		408: false, 429: false,
		500: false, 502: false, 503: false, 504: false,
	} {
		assert.Equal(t, want, notsent.Refusal(status), status)
	}
}

func TestTracker_unsettled(t *testing.T) {
	first, a := notsent.Track(t.Context())
	second, b := notsent.Track(first)
	assert.False(t, a.Unsettled())
	notsent.Reached(second)
	notsent.Report(second, errRefused, "refused")
	assert.False(t, b.Unsettled(), "only an outcome counts")
	derived, cancel := context.WithCancel(second)
	defer cancel()
	notsent.Unsettled(derived)
	assert.True(t, b.Unsettled())
	assert.False(t, a.Unsettled(), "the inner tracker has its own state")
	notsent.Reached(second)
	assert.True(t, b.Unsettled(), "a later attempt does not take it back")
	assert.NotPanics(t, func() {
		notsent.Unsettled(t.Context())
		notsent.Unsettled(nil) //nolint:staticcheck // allowed, as for a report
	})
}
