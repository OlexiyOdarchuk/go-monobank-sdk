package notsent

import (
	"errors"
	"net"
	"net/http"
	"net/url"
)

// Call collects, over the attempts of one call, whether any of them may have
// reached the server. It is for one goroutine.
type Call struct{ sent bool }

// Attempted records an attempt that was given to the transport. reports is
// what [Reports] gave for its client.
func (c *Call) Attempted(err error, conn *Connection, reports func() bool) {
	if err == nil || !conn.Failed() || reports == nil || !reports() {
		c.sent = true
	}
}

// Do sends req with do, a client's Do method, and records the attempt. If the
// context of req has ended, it returns the context's error and sends nothing.
func (c *Call) Do(do func(*http.Request) (*http.Response, error), reports func() bool, req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}

		return nil, err
	}
	req, conn := Watch(req)
	resp, err := do(req)
	c.Attempted(err, conn, reports)

	return resp, err
}

// End returns err, the error the call ends with, so that [IsNotSent] answers
// for this call. An error that an authorizer, a limiter or a transport took
// from a call of its own may have an answer inside, which is about that call.
func (c *Call) End(err error) error {
	if err == nil || c.sent && !IsNotSent(err) {
		return err
	}
	// The error of a transport stays a *url.Error, which a caller may expect
	// at the top.
	if u, ok := err.(*url.Error); ok && u != nil { //nolint:errorlint // only the top-level one
		marked := *u
		marked.Err = mark(u.Err, c.sent)

		return &marked
	}

	return mark(err, c.sent)
}

func mark(err error, sent bool) error {
	o := outcome{error: err, sent: sent}
	if n, ok := err.(net.Error); ok { //nolint:errorlint // what a type assertion saw before, it still does
		return &netOutcome{outcome: o, net: n}
	}

	return &o
}

// outcome is an error with the answer to whether its call was sent.
type outcome struct {
	error

	sent bool
}

func (o *outcome) Unwrap() error    { return o.error }
func (o *outcome) reachedAny() bool { return o.sent }

// netOutcome is the outcome of a [net.Error]: a [*url.Error] asks the error
// in it, and none further inside, whether it is a timeout.
type netOutcome struct {
	outcome

	net net.Error
}

func (o *netOutcome) Timeout() bool   { return o.net.Timeout() }
func (o *netOutcome) Temporary() bool { return o.net.Temporary() } //nolint:staticcheck // part of net.Error

// IsNotSent reports whether err is of a [Call] none of whose attempts reached
// the server. The outermost answer counts. A join is not looked into: its
// other error may be of a request that was sent.
func IsNotSent(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if o, ok := err.(interface{ reachedAny() bool }); ok { //nolint:errorlint // each level is looked at
			return !o.reachedAny()
		}
	}

	return false
}
