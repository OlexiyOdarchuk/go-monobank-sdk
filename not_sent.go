package monobank

import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"

// NotSent reports whether err, returned by a client of this SDK, is of a call
// that certainly did not reach the server, so the bank has not acted on it:
//
//   - the client refused the request: its settings, its token or the
//     authorizer, an invalid header;
//   - the wait in the client's limiter failed, or the context ended there;
//   - no attempt got a connection: it was refused, the host name was not
//     found, the TLS handshake failed. That is known only with the standard
//     transport, an [*http.Client] whose Transport is nil or an
//     [*http.Transport]; another one may not report its connections.
//
// A call that was repeated counts as not sent only if this is true of every
// attempt. A method that makes several requests, such as an iterator or
// polling, returns the error of one of them, and the answer is about that one.
//
// false means "sent, or not known". After a lost answer, a timeout that began
// after connecting or any answer of the bank it is always false; so it is
// for an argument that a method refuses by itself, before it uses the client,
// and for an error joined with another one ([errors.Join], several %w).
// A nil err gives false.
//
// After true a payment may be made again without looking for the first one:
//
//	_, err := cli.CreateInvoice(ctx, req)
//	if err != nil && !monobank.NotSent(err) {
//	    // The outcome may be unknown: read the state before repeating.
//	}
func NotSent(err error) bool { return notsent.IsNotSent(err) }
