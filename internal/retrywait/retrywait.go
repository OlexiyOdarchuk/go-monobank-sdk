// Package retrywait marks the error of a call whose next attempt the root
// client refused to wait for, because the pause would last until the
// deadline of the call's context or longer.
//
// Such an error is a [context.DeadlineExceeded] that comes while the
// context is still live. A caller's rate limiter or HTTP client can fail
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

// IsPastDeadline reports whether err holds [ErrPastDeadline].
func IsPastDeadline(err error) bool { return errors.Is(err, ErrPastDeadline) }
