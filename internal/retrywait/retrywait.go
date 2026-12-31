// Package retrywait marks the error of a wait that the SDK refused, because
// it would last until the deadline of the call's context or longer: the
// pause before the next attempt, or the queue of a rate limiter.
//
// Such an error is a [context.DeadlineExceeded] that comes while the
// context is still live. A caller's own rate limiter or HTTP client can fail
// with a DeadlineExceeded of its own at the same moment, and that one says
// nothing about the context; acquiring's polling has to tell them apart.
package retrywait

import (
	"context"
	"errors"
)

type pastDeadline struct{}

func (pastDeadline) Error() string { return context.DeadlineExceeded.Error() }
func (pastDeadline) Unwrap() error { return context.DeadlineExceeded }

// ErrPastDeadline is the marked error. It reads as
// [context.DeadlineExceeded] and wraps it.
var ErrPastDeadline error = pastDeadline{}

// OnlyPastDeadline reports whether err is [ErrPastDeadline] or wraps it with
// no other cause beside it, such as the failure a pause was to follow.
func OnlyPastDeadline(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if _, ok := err.(pastDeadline); ok { //nolint:errorlint // each level is looked at
			return true
		}
	}

	return false
}

// IsPastDeadline reports whether err holds [ErrPastDeadline].
func IsPastDeadline(err error) bool { return errors.Is(err, ErrPastDeadline) }
