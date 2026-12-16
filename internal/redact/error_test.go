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

// panicError is an error whose Error panics.
type panicError struct{}

func (panicError) Error() string { panic("Error called") }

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
	require.NotPanics(t, func() { assert.Equal(t, panicError{}, redact.Error(panicError{}, hideValue)) })
}
