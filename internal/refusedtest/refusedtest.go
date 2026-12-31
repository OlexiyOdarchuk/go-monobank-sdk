// Package refusedtest gives this module's tests a refused connection. The
// port of a closed server does not: the system may give it at once to a server
// of a test in another process, which then gets the request.
package refusedtest

import (
	"context"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"syscall"
)

// After returns a client whose first n connections are real and whose next
// ones are refused. The transport is one of net/http, as the SDK's own is, so
// it reports to net/http/httptrace that it got no connection. It keeps no idle
// connection: each request asks for a new one.
func After(n int32) *http.Client {
	var asked atomic.Int32

	return &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if asked.Add(1) <= n {
				return new(net.Dialer).DialContext(ctx, network, addr)
			}

			return nil, &net.OpError{Op: "dial", Net: network, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		},
	}}
}
