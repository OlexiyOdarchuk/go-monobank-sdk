package notsent

import (
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
)

// Connection watches whether one attempt got a connection. Without one
// nothing of the request can have been sent, whatever the method, so the
// attempt may be repeated.
//
// The error alone does not say so. A failure to dial looks the same when a
// RoundTripper of the caller's has sent the request already and connects
// again, to refresh a token for example. [http.Transport] reports to
// net/http/httptrace when it begins to look for a connection and when it has
// one, on HTTP/1.1 and on HTTP/2, so both are watched.
//
// A transport that does not report, or that drops the request's context,
// leaves it unknown, which is not a failure to connect. One that sends the
// request without its context and then again with it is outside this.
type Connection struct {
	asked, used atomic.Bool
}

// Watch returns a copy of req to send, and what its attempt will show.
func Watch(req *http.Request) (*http.Request, *Connection) {
	c := &Connection{}
	ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GetConn:      func(string) { c.asked.Store(true) },
		GotConn:      func(httptrace.GotConnInfo) { c.used.Store(true) },
		WroteHeaders: func() { c.used.Store(true) },
	})

	return req.WithContext(ctx), c
}

// Failed reports whether the attempt certainly had no connection. Ask only
// after the attempt returned an error. A connection that was got, or anything
// written, settles the answer, whatever is asked for later.
func (c *Connection) Failed() bool { return c.asked.Load() && !c.used.Load() }
