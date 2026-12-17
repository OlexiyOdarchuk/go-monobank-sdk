package redact

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Unreadable is the text of a level whose Error method panics. The root
// package's redactError uses the same text.
const Unreadable = "error text unavailable: Error method panicked"

// Error returns a copy of err's chain with apply run over the text of
// every level and over the Op and URL of every *url.Error. Every level
// is scrubbed, because error trackers report the text of each one.
//
// A level is kept only if its Error, its fmt forms (%v, %+v, %s, %q and
// %#v) and its Unwrap do not panic, apply leaves its texts as they are,
// and the same holds for its chain below; so errors.Is on context errors
// and errors.As for *net.OpError still work. A *url.Error is rebuilt
// with the scrubbed Op, URL and Err, so it stays a *url.Error. A typed
// nil *url.Error becomes an error with the text "<nil>" that wraps
// nothing. Another level is replaced by an error with the scrubbed text,
// or [Unreadable] if its Error panics, that unwraps to the scrubbed
// chain below it and reports the Timeout and Temporary of the level it
// replaces; errors.As no longer reaches that level's own type. The
// replacement prints the same text for every fmt verb.
func Error(err error, apply func(string) string) error {
	if clean(err, apply) {
		return err
	}
	if isNilURLError(err) {
		return &scrubbedError{scrubbedBase: scrubbedBase{msg: "<nil>"}}
	}
	if ue, ok := urlError(err); ok {
		return &url.Error{Op: apply(ue.Op), URL: apply(ue.URL), Err: Error(ue.Err, apply)}
	}
	l := inspect(err)
	base := scrubbedBase{msg: Unreadable, orig: err}
	if l.errorOK {
		base.msg = apply(l.texts[0])
	}
	switch {
	case l.many != nil:
		out := make([]error, len(l.many))
		for i, e := range l.many {
			out[i] = Error(e, apply)
		}

		return &scrubbedErrors{scrubbedBase: base, inner: out}
	case l.one != nil:
		return &scrubbedError{scrubbedBase: base, inner: Error(l.one, apply)}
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
	if err == nil {
		return
	}
	visit(err)
	if isNilURLError(err) {
		return // its Unwrap would dereference nil
	}
	l := unwrap(err)
	for _, e := range l.many {
		walk(e, visit)
	}
	walk(l.one, visit)
}

// clean reports whether err's chain can be kept as it is: every level
// is readable and apply changes none of its texts.
func clean(err error, apply func(string) string) bool {
	if err == nil {
		return true
	}
	if isNilURLError(err) {
		return false
	}
	l := inspect(err)
	if !l.ok {
		return false
	}
	for _, s := range l.texts {
		if apply(s) != s {
			return false
		}
	}
	if ue, ok := urlError(err); ok && (apply(ue.Op) != ue.Op || apply(ue.URL) != ue.URL) {
		return false
	}
	for _, e := range l.many {
		if !clean(e, apply) {
			return false
		}
	}

	return clean(l.one, apply)
}

// level is what fmt and errors.Unwrap read from one error.
type level struct {
	// texts are Error followed by the fmt forms.
	texts []string
	// errorOK is false if Error panics or its text holds a panic that
	// fmt recovered.
	errorOK bool
	// ok is false if any of the methods behind texts or Unwrap panics,
	// or a text holds a panic that fmt recovered.
	ok   bool
	one  error
	many []error
}

// fmtVerbs are the forms error trackers and loggers print.
var fmtVerbs = []string{"%v", "%+v", "%s", "%q", "%#v"}

// inspect reads e the way fmt and errors.Unwrap do. fmt recovers a
// panic in Error, Format or GoString and prints its value with the
// text, so a text with such a panic counts as unreadable too.
func inspect(e error) level {
	l := unwrap(e)
	s, ok := protect(e.Error)
	l.errorOK = ok && !strings.Contains(s, fmtPanic)
	l.ok = l.ok && l.errorOK
	l.texts = append(l.texts, s)
	for _, verb := range fmtVerbs {
		s, ok := protect(func() string { return fmt.Sprintf(verb, e) })
		l.ok = l.ok && ok && !strings.Contains(s, fmtPanic)
		l.texts = append(l.texts, s)
	}

	return l
}

// fmtPanic is how fmt starts the text of a panic it recovered.
const fmtPanic = "(PANIC="

// unwrap returns the errors e wraps; ok is false if Unwrap panics.
func unwrap(e error) (l level) {
	l.ok = true
	defer func() {
		if recover() != nil {
			l = level{}
		}
	}()
	switch x := e.(type) { //nolint:errorlint // walks the chain by hand
	case interface{ Unwrap() []error }:
		l.many = x.Unwrap()
		if l.many == nil {
			l.many = []error{}
		}
	case interface{ Unwrap() error }:
		l.one = x.Unwrap()
	}

	return l
}

// protect calls f; ok is false if f panics.
func protect(f func() string) (s string, ok bool) {
	defer func() {
		if recover() != nil {
			s, ok = "", false
		}
	}()

	return f(), true
}

// urlError returns e as a *url.Error if it is a non-nil one. A typed
// nil *url.Error panics on any field or method access.
func urlError(e error) (*url.Error, bool) {
	ue, ok := e.(*url.Error) //nolint:errorlint // each level is checked on its own

	return ue, ok && ue != nil
}

// isNilURLError reports whether e is a typed nil *url.Error.
func isNilURLError(e error) bool {
	ue, ok := e.(*url.Error) //nolint:errorlint // each level is checked on its own

	return ok && ue == nil
}

// scrubbedBase is the part shared by [scrubbedError] and
// [scrubbedErrors]: they stand in for an error whose text held values
// or could not be read.
type scrubbedBase struct {
	msg  string
	orig error // only for Timeout and Temporary; never unwrapped to
}

func (e *scrubbedBase) Error() string { return e.msg }

// GoString makes %#v print the scrubbed text, as Go syntax for an error
// with that text, and not the fields.
func (e *scrubbedBase) GoString() string { return "errors.New(" + strconv.Quote(e.msg) + ")" }

// Timeout reports what the replaced error reports, so that
// err.(net.Error).Timeout() and url.Error.Timeout give the same answer
// as before. It is false if that method panics.
func (e *scrubbedBase) Timeout() (timeout bool) {
	t, ok := e.orig.(interface{ Timeout() bool }) //nolint:errorlint // mirrors the method of the replaced error, as url.Error does
	if !ok {
		return false
	}
	defer func() {
		if recover() != nil {
			timeout = false
		}
	}()

	return t.Timeout()
}

// Temporary reports what the replaced error reports; see Timeout.
func (e *scrubbedBase) Temporary() (temporary bool) {
	t, ok := e.orig.(interface{ Temporary() bool }) //nolint:errorlint // mirrors the method of the replaced error, as url.Error does
	if !ok {
		return false
	}
	defer func() {
		if recover() != nil {
			temporary = false
		}
	}()

	return t.Temporary()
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
