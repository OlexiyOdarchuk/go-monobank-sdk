package notsent_test

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

// withMark is an error type of a package that always leaves the outcome open.
type withMark struct {
	notsent.Open

	err error
}

func (e *withMark) Error() string { return "accepted: " + e.err.Error() }
func (e *withMark) Unwrap() error { return e.err }

// opaque hides what it was made of.
type opaque struct{ error }

// The mark is found wherever an application may have put the error, and it
// never stands together with "not sent".
func TestIsOpen(t *testing.T) {
	var none, sent, left notsent.Call
	sent.Attempted(false)
	left.Attempted(false)
	unsent := none.End(io.EOF)
	open := left.End(left.LeaveOpen(fmt.Errorf("%w; it may have been done", io.EOF)))
	sentinel := notsent.OpenSentinel("it may have been done")
	refused := sent.End(io.EOF)
	for name, tc := range map[string]struct {
		err           error
		open, notSent bool
	}{
		"nil":                              {},
		"any error":                        {err: io.EOF},
		"open":                             {err: open, open: true},
		"wrapped":                          {err: fmt.Errorf("a: %w", fmt.Errorf("b: %w", open)), open: true},
		"text only":                        {err: errors.New(open.Error())},
		"hidden by its type":               {err: opaque{open}},
		"joined, first":                    {err: errors.Join(open, io.EOF), open: true},
		"joined, last":                     {err: errors.Join(io.EOF, open), open: true},
		"several causes":                   {err: fmt.Errorf("%w, %w, %w", io.EOF, open, refused), open: true},
		"a join in a join":                 {err: errors.Join(io.EOF, fmt.Errorf("a: %w", errors.Join(refused, open))), open: true},
		"a join of others":                 {err: errors.Join(io.EOF, refused, unsent)},
		"beside one that was not sent":     {err: errors.Join(unsent, open), open: true},
		"sentinel":                         {err: sentinel, open: true},
		"sentinel beside the answer":       {err: fmt.Errorf("%w: %w", sentinel, io.EOF), open: true},
		"words of a package":               {err: notsent.Openf("it may have been done: %w", io.EOF), open: true},
		"type of a package":                {err: fmt.Errorf("a: %w", &withMark{err: io.EOF}), open: true},
		"refused":                          {err: refused},
		"not sent":                         {err: fmt.Errorf("a: %w", unsent), notSent: true},
		"words around one not sent":        {err: notsent.Openf("a: %w", unsent), notSent: true},
		"type around one not sent":         {err: &withMark{err: unsent}, notSent: true},
		"words around one not sent, in ot": {err: errors.Join(io.EOF, notsent.Openf("a: %w", unsent))},
	} {
		assert.Equal(t, tc.open, notsent.IsOpen(tc.err), name)
		assert.Equal(t, tc.notSent, notsent.IsNotSent(tc.err), name)
	}
	assert.EqualError(t, open, "EOF; it may have been done")
	require.ErrorIs(t, open, io.EOF)
}

// What an error took from another call is not the answer for this one.
func TestCall_openErrorOfAnotherCall(t *testing.T) {
	var other notsent.Call
	other.Attempted(false)
	foreign := other.End(other.LeaveOpen(io.EOF))
	require.True(t, notsent.IsOpen(foreign))
	var never notsent.Call
	notSent := never.End(io.EOF)

	for name, wrap := range map[string]func(error) error{
		"as it is":  func(err error) error { return err },
		"wrapped":   func(err error) error { return fmt.Errorf("token: %w", err) },
		"transport": func(err error) error { return &url.Error{Op: "Get", URL: "/x", Err: err} },
		"joined":    func(err error) error { return errors.Join(err, io.ErrNoProgress) },
	} {
		var read, unsent, left notsent.Call
		read.Attempted(false)
		err := read.End(wrap(foreign))
		assert.False(t, notsent.IsOpen(err), "a read, %s", name)
		assert.False(t, notsent.IsNotSent(err), "a read, %s", name)
		require.ErrorIs(t, err, io.EOF)
		assert.False(t, notsent.IsNotSent(read.End(wrap(notSent))), "a read, %s", name)

		err = unsent.End(wrap(foreign))
		assert.False(t, notsent.IsOpen(err), "not sent, %s", name)
		assert.True(t, notsent.IsNotSent(err), "not sent, %s", name)

		left.Attempted(false)
		err = left.End(left.LeaveOpen(wrap(notSent)))
		assert.True(t, notsent.IsOpen(err), "a write, %s", name)
		assert.False(t, notsent.IsNotSent(err), "a write, %s", name)
	}
}
