package redact_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

var hideValue = strings.NewReplacer("value", redact.Mask).Replace

type timeoutError struct{ msg string }

func (e *timeoutError) Error() string { return e.msg }
func (e *timeoutError) Timeout() bool { return true }

func TestErrorKeepsCleanChain(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://host/path", Err: context.Canceled}
	assert.Same(t, err, redact.Error(err, hideValue))
	assert.NoError(t, redact.Error(nil, hideValue))
}

func TestErrorScrubsEveryLevel(t *testing.T) {
	opErr := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("refused")}
	inner := &url.Error{Op: "Get", URL: "https://host/value", Err: opErr}
	joined := errors.Join(fmt.Errorf("first value: %w", inner), &timeoutError{msg: "second value"})
	err := redact.Error(&url.Error{Op: "Get", URL: "https://host/value", Err: joined}, hideValue)

	for e := err; e != nil; e = errors.Unwrap(e) {
		assert.NotContains(t, e.Error(), "value")
	}
	var ue *url.Error
	require.ErrorAs(t, err, &ue, "a *url.Error stays one")
	assert.Equal(t, "https://host/***", ue.URL)
	var gotOp *net.OpError
	require.ErrorAs(t, err, &gotOp, "a clean level is kept")
	assert.Same(t, opErr, gotOp)
	var tErr *timeoutError
	assert.False(t, errors.As(err, &tErr), "a scrubbed level's own type is not reachable")
	var nested *url.Error
	require.ErrorAs(t, ue.Err, &nested)
	assert.Equal(t, "https://host/***", nested.URL)
	assert.Equal(t, []string{"https://host/value", "https://host/value"}, redact.URLErrorURLs(&url.Error{URL: "https://host/value", Err: inner}))
}

func TestErrorKeepsTimeout(t *testing.T) {
	err := redact.Error(&url.Error{Op: "Get", URL: "https://host/value", Err: &timeoutError{msg: "timeout for value"}}, hideValue)
	var ue *url.Error
	require.ErrorAs(t, err, &ue)
	assert.NotContains(t, ue.Error(), "value")
	assert.True(t, ue.Timeout())
}

// mark is in panic values and fields that are not part of an error's
// text; it must not appear in any form of a scrubbed chain.
const mark = "MARK-1"

// panicError is an error whose Error panics.
type panicError struct{}

func (panicError) Error() string { panic(mark) }

// lazyError formats the error it wraps each time Error is called.
type lazyError struct{ err error }

func (e lazyError) Error() string { return fmt.Sprintf("lazy: %v", e.err) }
func (e lazyError) Unwrap() error { return e.err }

// formatPanicError has a readable Error but a Format that panics.
type formatPanicError struct{}

func (formatPanicError) Error() string          { return "format fails" }
func (formatPanicError) Format(fmt.State, rune) { panic(mark) }
func (formatPanicError) Timeout() bool          { return true }

// goStringPanicError has a readable Error but a GoString that panics.
type goStringPanicError struct{}

func (goStringPanicError) Error() string    { return "gostring fails" }
func (goStringPanicError) GoString() string { panic(mark) }

// unwrapPanicError has a readable Error but an Unwrap that panics.
type unwrapPanicError struct{}

func (unwrapPanicError) Error() string { return "unwrap fails" }
func (unwrapPanicError) Unwrap() error { panic(mark) }

// fieldError holds a value in a field that its Error does not show.
type fieldError struct{ path string }

func (e fieldError) Error() string { return "request failed" }

// timeoutPanicError has a Timeout that panics.
type timeoutPanicError struct{}

func (timeoutPanicError) Error() string { return "timeout value" }
func (timeoutPanicError) Timeout() bool { panic(mark) }

func TestErrorWithTypedNilURLError(t *testing.T) {
	inner := errors.Join(fmt.Errorf("w: %w", (*url.Error)(nil)), errors.New("cause value"))
	var err error
	require.NotPanics(t, func() {
		err = redact.Error(&url.Error{Op: "Get", URL: "https://host/value", Err: inner}, hideValue)
	})
	assert.NotContains(t, err.Error(), "value")
	require.NotPanics(t, func() { _ = redact.URLErrorURLs(inner) })
	assert.Empty(t, redact.URLErrorURLs(inner))
	assert.Equal(t, []string{"https://host/value"}, redact.URLErrorURLs(&url.Error{URL: "https://host/value", Err: inner}))
}

func TestErrorWithPanickingErrorText(t *testing.T) {
	inner := errors.Join(panicError{}, errors.New("cause value"))
	var err error
	require.NotPanics(t, func() {
		err = redact.Error(&url.Error{Op: "Get", URL: "https://host/value", Err: inner}, hideValue)
	})
	var ue *url.Error
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, "https://host/***", ue.URL)
	for e := ue.Err; e != nil; e = errors.Unwrap(e) {
		assert.NotContains(t, e.Error(), "value")
	}
	require.NotPanics(t, func() { assert.EqualError(t, redact.Error(panicError{}, hideValue), redact.Unreadable) })
}

// assertEveryLevel checks every form fmt prints of every level of err.
func assertEveryLevel(t *testing.T, err error, check func(t *testing.T, s string)) {
	t.Helper()
	if err == nil {
		return
	}
	for _, verb := range []string{"%v", "%+v", "%s", "%q", "%#v"} {
		var s string
		require.NotPanics(t, func() { s = fmt.Sprintf(verb, err) })
		check(t, s)
	}
	require.NotPanics(t, func() { check(t, err.Error()) })
	switch x := err.(type) { //nolint:errorlint // every level is checked
	case interface{ Unwrap() []error }:
		for _, e := range x.Unwrap() {
			assertEveryLevel(t, e, check)
		}
	case interface{ Unwrap() error }:
		assertEveryLevel(t, x.Unwrap(), check)
	}
}

func TestErrorEveryLevelIsScrubbed(t *testing.T) {
	const reqURL = "https://host/value"
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"Error panics", panicError{}, redact.Unreadable},
		{"url.Error around an Error that panics", &url.Error{Op: "Get", URL: "https://host/path", Err: panicError{}},
			`Get "https://host/path": ` + redact.Unreadable},
		{"wrapped at creation", fmt.Errorf("get %s: %w", reqURL, panicError{}), redact.Unreadable},
		{"wrapped lazily", lazyError{panicError{}}, redact.Unreadable},
		{"joined", errors.Join(errors.New("cause value"), panicError{}), redact.Unreadable},
		{"typed nil url.Error", (*url.Error)(nil), "<nil>"},
		{"url.Error around a typed nil", &url.Error{Op: "Get", URL: reqURL, Err: (*url.Error)(nil)},
			`Get "https://host/***": <nil>`},
		{"Format panics", formatPanicError{}, "format fails"},
		{"wrapped Format that panics", fmt.Errorf("get: %w", formatPanicError{}), redact.Unreadable},
		{"GoString panics", goStringPanicError{}, "gostring fails"},
		{"Unwrap panics", unwrapPanicError{}, "unwrap fails"},
		{"value in a field", &url.Error{Op: "Get", URL: "https://host/path", Err: fieldError{path: reqURL}},
			`Get "https://host/path": request failed`},
		{"Op holds a value", &url.Error{Op: "Get value", URL: "https://host/path", Err: context.Canceled},
			`Get *** "https://host/path": context canceled`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			require.NotPanics(t, func() { err = redact.Error(tc.err, hideValue) })
			assert.Equal(t, tc.want, err.Error())
			assertEveryLevel(t, err, func(t *testing.T, s string) {
				t.Helper()
				assert.NotContains(t, s, mark)
				assert.NotContains(t, s, "value")
				assert.NotContains(t, s, "PANIC")
			})
			var ue *url.Error
			if errors.As(err, &ue) {
				assert.NotNil(t, ue, "no typed nil *url.Error in the chain")
			}
		})
	}
}

func TestErrorKeepsCausesBelowUnreadableLevel(t *testing.T) {
	inner := lazyError{errors.Join(panicError{}, context.DeadlineExceeded)}
	err := redact.Error(&url.Error{Op: "Get", URL: "https://host/value", Err: inner}, hideValue)
	assert.ErrorIs(t, err, context.DeadlineExceeded)

	err = redact.Error(formatPanicError{}, hideValue)
	var ne interface{ Timeout() bool }
	require.ErrorAs(t, err, &ne)
	assert.True(t, ne.Timeout(), "the replaced level's Timeout is reported")

	err = redact.Error(fmt.Errorf("get: %w", timeoutPanicError{}), hideValue)
	require.ErrorAs(t, err, &ne)
	require.NotPanics(t, func() { assert.False(t, ne.Timeout()) })
}
