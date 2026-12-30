// Package apphook calls the application's functions of the webhook handlers.
package apphook

import "errors"

// Report calls onError, which may be nil, with err unless that is nil. A
// panic of onError ends here: by then the answer is decided and an event may
// be handled and recorded, so a broken log must not take the answer away.
func Report(onError func(error), err error) {
	if onError == nil || err == nil {
		return
	}
	defer func() { _ = recover() }()
	onError(err)
}

// Serve runs serve, a handler's work on one request. A panic in it, of the
// application's function, goes on to net/http, which ends the connection
// or the stream without an answer; onError hears of it first, without the
// panic's value. It is not recovered here, so the server's log has the
// original stack.
func Serve(onError func(error), pkg string, serve func()) {
	returned := false
	defer func() {
		if !returned {
			Report(onError, errors.New(pkg+": a function of the application panicked"))
		}
	}()
	serve()
	returned = true
}
