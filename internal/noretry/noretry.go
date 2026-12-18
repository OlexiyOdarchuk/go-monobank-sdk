// Package noretry marks a request that the root client must send once,
// whatever its HTTP method and retry policy.
//
// The root client decides retries by method: GET and DELETE are
// repeated after a 5xx, POST and PATCH only with an Idempotency-Key or
// WithUnsafeRetries. Some endpoints are not safe to repeat even though
// their method is, for example a GET that makes the bank send an email.
// The package that owns such an endpoint marks the request's context,
// and Client.Do sends a marked request once. The key is unexported and
// the package is internal, so only the SDK can set the mark: it is not
// part of the public API, and a caller cannot turn retries back on for
// a marked endpoint.
//
// The root client's loop is not the only one that repeats a request:
// net/http's transport sends a GET again by itself after a reused
// connection breaks. [DisableReplay] closes that one.
package noretry

import (
	"context"
	"io"
	"net/http"
)

// key is the context key of the mark.
type key struct{}

// With returns a copy of ctx that marks a request as one to send once.
// Mark only the request's context: a context derived from the result
// carries the mark too, so passing it on to another call would stop
// that call's retries as well.
func With(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, true)
}

// Is reports whether ctx carries the mark set by [With].
func Is(ctx context.Context) bool {
	marked, _ := ctx.Value(key{}).(bool)

	return marked
}

// DisableReplay makes net/http's transport put req on the wire at most
// once. Call it on a marked request just before it is sent.
//
// Below the root client's retry loop, http.Transport has a retry of its
// own: when a reused keep-alive connection fails before the first byte
// of the response, it sends the request again on a new connection. The
// server may have read the request and acted on it before the
// connection broke, so for a request that must not be repeated this is
// as bad as a retry after a 5xx, and [With] does not reach it.
//
// The transport repeats a request only if Request.isReplayable says so
// (shouldRetryRequest in net/http/transport.go). That holds for a
// request with no body, or with a body it can reopen (GetBody is set),
// whose method is GET, HEAD, OPTIONS or TRACE or which carries an
// Idempotency-Key or X-Idempotency-Key header. A request that has a
// body and no GetBody is never repeated, whatever its method, because
// the transport cannot send the body twice; its other retry, after a
// write that put nothing on the wire, needs a zero length or GetBody
// too. HTTP/2 follows the same rule for its own retry (a refused
// stream, GOAWAY).
//
// So a request with a body loses its GetBody, and a body-less one that
// the transport would repeat gets an empty body that is not
// [http.NoBody]. This touches only the request, so it works with any
// Client, Transport or RoundTripper the caller passes. For GET, HEAD,
// OPTIONS and DELETE the HTTP/1 transport reads one byte of such a
// body, sees EOF and sends the request without a body, as before.
// HTTP/2 sends an empty DATA frame that ends the stream. Any other
// method would go out with an empty chunked body; the SDK marks no such
// request. A request the transport would not repeat anyway is left
// alone.
//
// The cost is a request the transport could have retried safely,
// because it had written nothing yet, which now fails. Callers of a
// marked endpoint already read any error as "the action may or may not
// have happened".
func DisableReplay(req *http.Request) {
	if req.Body != nil && req.Body != http.NoBody {
		req.GetBody = nil

		return
	}
	if !transportWouldReplay(req) {
		return
	}
	req.Body = emptyBody{}
}

// transportWouldReplay reports whether net/http would repeat a
// body-less req. It restates Request.isReplayable, which is not
// exported; a change there shows up in the transport test of the root
// package, which fails when a marked request reaches the server twice.
func transportWouldReplay(req *http.Request) bool {
	switch req.Method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	}

	return len(req.Header.Values("Idempotency-Key")) > 0 ||
		len(req.Header.Values("X-Idempotency-Key")) > 0
}

// emptyBody is a body with no bytes. It must not be [http.NoBody]: the
// transport tests for that value, and treats it as "no body".
type emptyBody struct{}

func (emptyBody) Read([]byte) (int, error) { return 0, io.EOF }

func (emptyBody) Close() error { return nil }
