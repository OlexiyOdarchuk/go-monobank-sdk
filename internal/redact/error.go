package redact

import "net/url"

// Error returns a copy of err's chain with apply run over the text of
// every level and over the URL of every *url.Error. Every level is
// scrubbed, because error trackers report the text of each one.
//
// A level whose text, and whose chain below, apply leaves as it is is
// kept, so errors.Is on context errors and errors.As for *net.OpError
// still work. A *url.Error is rebuilt with the scrubbed URL and Err, so
// it stays a *url.Error. Another level is replaced by an error with the
// scrubbed text that unwraps to the scrubbed chain below it and reports
// the Timeout and Temporary of the level it replaces; errors.As no
// longer reaches that level's own type.
//
// The root package's redactError works the same way.
func Error(err error, apply func(string) string) error {
	if clean(err, apply) {
		return err
	}
	if ue, ok := urlError(err); ok {
		return &url.Error{Op: ue.Op, URL: apply(ue.URL), Err: Error(ue.Err, apply)}
	}
	base := scrubbedBase{msg: apply(text(err)), orig: err}
	switch x := err.(type) { //nolint:errorlint // rebuilds the chain level by level
	case interface{ Unwrap() []error }:
		inner := x.Unwrap()
		out := make([]error, len(inner))
		for i, e := range inner {
			out[i] = Error(e, apply)
		}

		return &scrubbedErrors{scrubbedBase: base, inner: out}
	case interface{ Unwrap() error }:
		return &scrubbedError{scrubbedBase: base, inner: Error(x.Unwrap(), apply)}
	default:
		return &scrubbedError{scrubbedBase: base}
	}
}

// URLErrorURLs returns the URL of every *url.Error in err's chain, so
// that a caller can add replacements for URLs it did not build, such as
// a redirect target or the request of a nested client.
func URLErrorURLs(err error) []string {
	var out []string
	walk(err, func(e error) {
		if ue, ok := urlError(e); ok {
			out = append(out, ue.URL)
		}
	})

	return out
}

func walk(err error, visit func(error)) {
	for err != nil {
		visit(err)
		if ue, ok := err.(*url.Error); ok && ue == nil { //nolint:errorlint // each level is visited
			return // its Unwrap would dereference nil
		}
		switch x := err.(type) { //nolint:errorlint // walks the chain by hand
		case interface{ Unwrap() []error }:
			for _, e := range x.Unwrap() {
				walk(e, visit)
			}

			return
		case interface{ Unwrap() error }:
			err = x.Unwrap()
		default:
			return
		}
	}
}

// clean reports whether apply changes no text in err's chain.
func clean(err error, apply func(string) string) bool {
	ok := true
	walk(err, func(e error) {
		if s := text(e); apply(s) != s {
			ok = false
		}
		if ue, isURL := urlError(e); isURL && apply(ue.URL) != ue.URL {
			ok = false
		}
	})

	return ok
}

// urlError returns e as a *url.Error if it is a non-nil one. A typed
// nil *url.Error panics on any field or method access.
func urlError(e error) (*url.Error, bool) {
	ue, ok := e.(*url.Error) //nolint:errorlint // each level is checked on its own

	return ue, ok && ue != nil
}

// text is e.Error(), or [Mask] if that panics, as it does for a typed
// nil of most error types: scrubbing runs on the way to a log or an
// error tracker and must not crash the caller.
func text(e error) (s string) {
	defer func() {
		if recover() != nil {
			s = Mask
		}
	}()

	return e.Error()
}

// scrubbedBase is the part shared by [scrubbedError] and
// [scrubbedErrors]: they stand in for an error whose text held values.
type scrubbedBase struct {
	msg  string
	orig error // only for Timeout and Temporary; never unwrapped to
}

func (e *scrubbedBase) Error() string { return e.msg }

// Timeout reports what the replaced error reports, so that
// err.(net.Error).Timeout() and url.Error.Timeout give the same answer
// as before.
func (e *scrubbedBase) Timeout() bool {
	t, ok := e.orig.(interface{ Timeout() bool }) //nolint:errorlint // mirrors the method of the replaced error, as url.Error does

	return ok && t.Timeout()
}

// Temporary reports what the replaced error reports; see Timeout.
func (e *scrubbedBase) Temporary() bool {
	t, ok := e.orig.(interface{ Temporary() bool }) //nolint:errorlint // mirrors the method of the replaced error, as url.Error does

	return ok && t.Temporary()
}

// scrubbedError replaces an error that wraps at most one error.
type scrubbedError struct {
	scrubbedBase
	inner error
}

func (e *scrubbedError) Unwrap() error { return e.inner }

// scrubbedErrors replaces an error that wraps several, as errors.Join
// does.
type scrubbedErrors struct {
	scrubbedBase
	inner []error
}

func (e *scrubbedErrors) Unwrap() []error { return e.inner }
