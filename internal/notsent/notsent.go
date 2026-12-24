// Package notsent marks the error of a call that ended before its request
// was given to the transport, so that nothing of it can have reached the
// server.
//
// An error of a write leaves open whether the server acted on it. The
// caller that has to know, as webhook/relay does when it changes the
// bank's webhook, cannot tell from the error alone: a context that ended
// in the client's rate limiter and one that ended while the answer was
// awaited give the same error. The client knows which it was.
//
// Set the mark only where the transport was certainly not called, in this
// attempt or an earlier one. Every error after that, a failed DNS lookup
// or a refused connection included, stays without it: an unmarked error
// costs the caller one more call, a wrong mark a wrong answer. monobank-rs
// draws the line in the same place.
package notsent

import "errors"

// marked is err with the text and the chain it had.
type marked struct {
	error
	why  string
	sent bool // set by Unmark: a mark further down the chain does not count
}

func (m *marked) Unwrap() error { return m.error }

// Mark returns err with the mark; nil stays nil. why is shown to the user
// in place of the error's text where that may hold a URL, so it must hold
// no value of the caller's.
func Mark(err error, why string) error {
	if err == nil {
		return nil
	}

	return &marked{error: err, why: why}
}

// Unmark returns the error of a request that was sent. A mark in it is of
// another request, one that a RoundTripper or a limiter of the caller's
// made with a client of its own; it is hidden from [Reason].
func Unmark(err error) error {
	if _, ok := Reason(err); !ok {
		return err
	}

	return &marked{error: err, sent: true}
}

// Reason reports whether err has the mark, and the why it was given.
func Reason(err error) (why string, ok bool) {
	m, ok := errors.AsType[*marked](err)
	if !ok || m.sent {
		return "", false
	}

	return m.why, true
}
