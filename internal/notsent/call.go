package notsent

import (
	"errors"
	"net"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
)

// Call collects, over the attempts of one call, whether any of them may have
// reached the server, and whether the call may have been done. It is for one
// goroutine.
type Call struct {
	sent bool
	open bool // see [Call.LeaveOpen]
}

// Attempted records an attempt that was given to the transport. unconnected is
// what [Connection.None] said of it.
func (c *Call) Attempted(unconnected bool) {
	if !unconnected {
		c.sent = true
	}
}

// Do sends req with h, as [transport.Do] does, and records the attempt. If the
// context of req has ended, it returns the context's error and sends nothing.
func (c *Call) Do(h *http.Client, req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}

		return nil, err
	}
	req, conn := Watch(req)
	resp, err := transport.Do(h, req)
	c.Attempted(conn.None(err, h))

	return resp, err
}

// End returns err, the error the call ends with, so that [IsNotSent] and
// [IsOpen] answer for this call. An error that an authorizer, a limiter or a transport took
// from a call of its own may have an answer inside, which is about that call.
func (c *Call) End(err error) error {
	if err == nil || c.sent && !IsNotSent(err) && IsOpen(err) == c.open {
		return err
	}
	// The error of a transport stays a *url.Error, which a caller may expect
	// at the top.
	if u, ok := err.(*url.Error); ok && u != nil { //nolint:errorlint // only the top-level one
		marked := *u
		marked.Err = c.mark(u.Err)

		return &marked
	}

	return c.mark(err)
}

func (c *Call) mark(err error) error {
	o := outcome{error: err, call: *c}
	if n, ok := err.(net.Error); ok { //nolint:errorlint // what a type assertion saw before, it still does
		return &netOutcome{outcome: o, net: n}
	}

	return &o
}

// answered is an error that has the answers for its call.
type answered interface {
	reachedAny() bool
	leftOpen() bool
}

// outcome is an error with what is known of its call.
type outcome struct {
	error

	call Call
}

func (o *outcome) Unwrap() error    { return o.error }
func (o *outcome) reachedAny() bool { return o.call.sent }
func (o *outcome) leftOpen() bool   { return o.call.open }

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
		if o, ok := err.(answered); ok { //nolint:errorlint // each level is looked at
			return !o.reachedAny()
		}
	}

	return false
}
