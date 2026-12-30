package notsent

import (
	"net/http"
	"net/http/httptrace"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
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
// Only the transport of net/http itself is known to report every connection
// of a request, see [Reports]. What another one shows is not a proof.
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

// Failed reports whether the attempt had no connection, by what its transport
// reported. Ask only after the attempt returned an error. A connection that
// was got, or anything written, settles the answer, whatever is asked for
// later.
func (c *Connection) Failed() bool { return c.asked.Load() && !c.used.Load() }

// Reports returns a function that reports whether doer sends its requests
// through a plain [http.Transport], so that [Connection.Failed] can be relied
// on. It is false for any other client and any other RoundTripper, one that
// wraps an http.Transport included, and for an http.Transport whose
// TLSNextProto the caller filled, because that hands requests to code of the
// caller's.
//
// A protocol registered with [http.Transport.RegisterProtocol] cannot be
// seen from outside: a transport that has one for https is taken for a plain
// one.
//
// The transport is looked at on each call: a program may fill TLSNextProto or
// replace [http.DefaultTransport], which a client without a transport and
// the SDK's own one use, at any time.
func Reports(doer any) func() bool {
	c, ok := doer.(*http.Client)
	if !ok || c == nil {
		return func() bool { return false }
	}
	switch c.Transport {
	case nil:
		return func() bool { return plain(http.DefaultTransport) }
	case transport.Default:
		return func() bool { return plain(transport.Current(c.Transport)) }
	}

	return func() bool { return plain(c.Transport) }
}

func plain(rt http.RoundTripper) bool {
	tr, ok := rt.(*http.Transport)
	if !ok || tr == nil {
		return false
	}

	// net/http puts entries of its own into TLSNextProto on first use, and
	// they are told apart by the package of the function. Clone waits for that
	// first use, after which net/http only reads the map, so this does not race
	// with a request.
	_ = tr.Clone()
	for _, next := range tr.TLSNextProto {
		// A nil function has no name.
		if !strings.HasPrefix(runtime.FuncForPC(reflect.ValueOf(next).Pointer()).Name(), "net/http.") {
			return false
		}
	}

	return true
}
