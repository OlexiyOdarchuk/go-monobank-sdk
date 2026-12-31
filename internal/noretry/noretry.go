// Package noretry marks a request that the root client must send once,
// whatever its HTTP method and retry policy.
//
// The root client decides retries by method: GET and DELETE are
// repeated after a 5xx, POST and PATCH only with an Idempotency-Key or
// WithUnsafeRetries. Some endpoints are not safe to repeat even though
// their method is, for example a GET that makes the bank send an email,
// and a call that moves money must not be repeated on any setting.
// The package that owns such an endpoint marks the request's context,
// and Client.Do sends a marked request once. An attempt that got no
// connection sent nothing, so another one may follow it (see package
// notsent). A request hook gets a context without the mark. The key is unexported and
// the package is internal, so only the SDK can set the mark: it is not
// part of the public API, and a caller cannot turn retries back on for
// a marked endpoint.
//
// The root client's loop is not the only one that repeats a request:
// net/http's transport sends a GET again by itself after a reused
// connection breaks. [DisableReplay] closes that one, and [Guard] does
// the same for a write without an idempotency key, without changing how it
// looks on the wire. The root client uses one of the two for every write, so
// that its own loop makes, and counts, every repeat.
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
//
// A nil ctx stays nil, for net/http to refuse with its error.
func With(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}

	return context.WithValue(ctx, key{}, true)
}

// Without returns a copy of ctx without the mark, for code of the caller's
// that may use it for a call of its own.
func Without(ctx context.Context) context.Context {
	return context.WithValue(ctx, key{}, false)
}

// Is reports whether ctx carries the mark set by [With].
func Is(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(key{}).(bool)

	return marked
}

// DisableReplay makes net/http's transport put req on the wire at most
// once. Call it just before the request is sent, on a marked request, on a
// write with an idempotency key, or on a POST or PATCH with a body that the
// retry rules do not allow to repeat; [Guard] is for the other writes.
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
// too. HTTP/2 also refuses to repeat a body it cannot reopen.
//
// So a request with a body loses its GetBody, and a body-less GET,
// HEAD, OPTIONS, DELETE, POST or PATCH gets an empty body that is not
// [http.NoBody], and no GetBody. Those are sealed whatever their
// headers: the request's headers are not final, because a RoundTripper
// of the caller's may add an Idempotency-Key after this runs. On
// HTTP/1.1, for the first four, the transport reads one byte of such a
// body, sees EOF and sends the request without a body, byte for byte as
// with http.NoBody. If the process is frozen for more than 200 ms at that
// moment, the transport gives up waiting for the byte and sends the GET with an empty chunked body, which the real API
// accepts. HTTP/2 sends an empty DATA frame that ends the stream.
//
// A body-less POST or PATCH looks different on the wire once sealed. On
// HTTP/1.1 it goes out with an empty chunked body in place of
// Content-Length: 0, on HTTP/2 without content-length: 0 and with the
// empty DATA frame. net/http gives no way to keep the zero length: it
// writes one only for a nil body or http.NoBody, and those are what the
// HTTP/2 transport repeats. The client uses [Guard] for one
// that is not marked or has no idempotency key, so only a marked one with a
// key is sealed.
//
// Other body-less methods are left alone: a body-less PUT goes through
// [Guard] unless it is marked, and the SDK marks none; TRACE must not carry a body at all. The mark alone does not
// cover them.
//
// Limits. This works with a caller's http.Client and Transport. A
// RoundTripper that replaces the body or sets GetBody, as one that
// buffers the body to log or sign it may, makes the request replayable
// again. A retry layer of the caller's own (a retrying RoundTripper, an
// HTTPDoer) is outside the mark.
//
// HTTP/2. The SDK's default client speaks HTTP/2 to the real API. There
// Go repeats a request only when the protocol guarantees the server did
// not process it: a refused stream, a GOAWAY, an unusable connection. A
// sealed request is repeated only in the last case, where nothing was
// sent. In the others the call now fails with an error that says
// "cannot retry ... define Request.GetBody". That advice does not apply
// here: a GetBody is what would allow the repeat. Read the error as for
// any marked request: if it came after the request was written, the
// action may have happened. Go 1.26 also repeats a request after an
// HTTP/2 stream reset with PROTOCOL_ERROR, which the server may have
// processed; this closes that repeat. Go 1.27 no longer makes it. The
// request is sealed the same way on every version.
//
// The cost is a request the transport could have retried safely, as it
// had written nothing yet or the server refused it, which now fails.
// Callers of a marked endpoint already read any error as "the action may
// or may not have happened".
func DisableReplay(req *http.Request) {
	// http.NewRequest sets GetBody for an empty reader too.
	req.GetBody = nil
	if req.Body != nil && req.Body != http.NoBody {
		return
	}
	switch req.Method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodDelete,
		http.MethodPost, http.MethodPatch:
		req.Body = emptyBody{}
	}
}

// emptyBody is a body with no bytes. It must not be [http.NoBody]: the
// transport tests for that value, and treats it as "no body".
type emptyBody struct{}

func (emptyBody) Read([]byte) (int, error) { return 0, io.EOF }

func (emptyBody) Close() error { return nil }
