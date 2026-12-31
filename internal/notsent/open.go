package notsent

import (
	"errors"
	"fmt"
	"slices"
)

// Open is embedded in an error type of a package whose every value leaves open
// whether the bank did what was asked. Embed it through an unexported alias, so
// that the type gets no exported field.
type Open struct{}

func (Open) leavesOpen() {}

// openError is an error of a call that changes something and may have done it.
// The functions that make one get the text that says so, and nothing else in the
// SDK says it, so the text and the mark cannot differ.
type openError struct {
	error
	Open
}

func (e *openError) Unwrap() error { return e.error }

// Openf is [fmt.Errorf] for the words in which a package says that a call may
// have been done.
func Openf(format string, args ...any) error {
	return &openError{error: fmt.Errorf(format, args...)}
}

// OpenError marks err, whose text already says so.
func OpenError(err error) error { return &openError{error: err} }

// openSentinel is a sentinel whose text says so: an error that wraps it is
// open too.
type openSentinel struct {
	text string
	Open
}

func (e *openSentinel) Error() string { return e.text }

// OpenSentinel is [errors.New] for such a sentinel.
func OpenSentinel(text string) error { return &openSentinel{text: text} }

// LeaveOpen marks err, with which the call ends, as one that may have been
// done. Only the caller of [Call.End] uses it.
func (c *Call) LeaveOpen(err error) error {
	c.open = true

	return OpenError(err)
}

// IsOpen reports whether err says that its call may have been done. It is never
// true together with [IsNotSent]. The outermost answer of a [Call] counts, as
// there, but a join is looked into: one open error in it is enough, since what
// it may have done does not depend on the others.
func IsOpen(err error) bool {
	for err != nil {
		if o, ok := err.(answered); ok { //nolint:errorlint // each level is looked at
			return o.leftOpen()
		}
		if _, ok := err.(interface{ leavesOpen() }); ok { //nolint:errorlint // as above
			return !IsNotSent(err)
		}
		if several, ok := err.(interface{ Unwrap() []error }); ok { //nolint:errorlint // as above
			return slices.ContainsFunc(several.Unwrap(), IsOpen)
		}
		err = errors.Unwrap(err)
	}

	return false
}
