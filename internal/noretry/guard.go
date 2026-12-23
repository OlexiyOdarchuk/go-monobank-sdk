package noretry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
)

// errNotRepeated is what [GuardError] reports in place of the context
// cancellation the guard uses to stop the transport.
var errNotRepeated = errors.New("the request was sent and got no response; it is not sent again")

// Guard returns a copy of req, which must have no body, that net/http's
// HTTP/2 transport does not send again once its headers were written.
// The request looks the same on the wire, which [DisableReplay] cannot
// offer for a body-less POST or PATCH. Call cancel after the response
// body is read, and pass the error of the send through [GuardError].
//
// It is built on net/http/httptrace. The HTTP/2 transport takes a
// connection for each attempt and reports it (GotConn) before it checks
// the context and writes. So a connection taken after the headers were
// written, with no response in between, means a second attempt, and the
// guard cancels the context there. An attempt that failed before the
// headers were written, as on a connection that turned out unusable, may
// still be followed by another.
//
// Limits. HTTP/1.1 is left alone: there the transport repeats a POST or
// PATCH without an idempotency key only if it wrote nothing. A
// RoundTripper of the caller's that sends the request again after a
// response, to refresh a token for example, works as before; one that
// does so after an error is stopped on HTTP/2. A RoundTripper that drops
// the request's context, or that does not report to httptrace, is
// outside the guard. Do not use it for a request with an idempotency
// key.
func Guard(req *http.Request) (guarded *http.Request, cancel context.CancelFunc) {
	ctx, cancelCause := context.WithCancelCause(req.Context())
	g := &guard{cancel: func() { cancelCause(errNotRepeated) }}
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn:              func(httptrace.GotConnInfo) { g.gotConn() },
		WroteHeaderField:     func(key string, _ []string) { g.wroteField(key) },
		WroteHeaders:         g.wroteHeaders,
		GotFirstResponseByte: func() { g.setSent(false) },
		Got1xxResponse: func(int, textproto.MIMEHeader) error {
			// Not the response yet: the stream can still be refused.
			g.setSent(true)

			return nil
		},
	})

	return req.WithContext(ctx), func() { cancelCause(nil) }
}

// GuardError returns err, the error of sending guarded. If the guard
// stopped a repeat, the cancellation in it is replaced: the caller's
// context was not canceled, so errors.Is(err, context.Canceled) must
// not say so.
func GuardError(guarded *http.Request, err error) error {
	if !errors.Is(context.Cause(guarded.Context()), errNotRepeated) ||
		(!errors.Is(err, context.Canceled) && !errors.Is(err, errNotRepeated)) {
		return err
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return &url.Error{Op: ue.Op, URL: ue.URL, Err: errNotRepeated}
	}

	return errNotRepeated
}

// guard is the state of one guarded request. The transport calls the
// hooks from several goroutines.
type guard struct {
	cancel func()

	mu    sync.Mutex
	http1 bool // the current attempt is on HTTP/1.1
	sent  bool // headers were written and no response came
}

func (g *guard) gotConn() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.http1 = false
	if g.sent {
		g.cancel()
	}
}

// wroteField tells HTTP/1.1 from HTTP/2: only the former writes a Host
// header, the latter has :authority. It runs before wroteHeaders.
func (g *guard) wroteField(key string) {
	if strings.EqualFold(key, "Host") {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.http1 = true
	}
}

// wroteHeaders skips HTTP/1.1, where the headers may still be in a
// buffer that never reaches the connection.
func (g *guard) wroteHeaders() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent = !g.http1
}

func (g *guard) setSent(sent bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent = sent && !g.http1
}
