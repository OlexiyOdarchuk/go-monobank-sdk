package monobank

import "github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"

// NotSent reports whether err, returned by a client of this SDK, is of a call
// that certainly did not reach the server, so the bank has not acted on it:
//
//   - the client refused the request: its settings, its token or the
//     authorizer, an invalid header;
//   - the wait in the client's limiter failed, or the context ended there or
//     before an attempt;
//   - no attempt got a connection: it was refused, the host name was not
//     found, the TLS handshake failed. That is known only with the transports
//     named in [WithRetry]; another one may not report its connections.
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
// After true a payment may be made again without looking for the first one.
// [MayHaveBeenDone] is the counterpart: it tells when to look. The two are never
// both true; both are false after a refusal of the bank, for example.
func NotSent(err error) bool { return notsent.IsNotSent(err) }

// MayHaveBeenDone reports whether err, returned by a client of this SDK, is of
// a call that changes something and that the bank may have carried out all the
// same: a payment made, an invoice created, a registry sent. The text of such an
// error says so too. Look for what the call makes before you repeat it, or repeat
// it with the same Idempotency-Key or external id, if the call takes one:
//
//	_, err := cli.PreparePayment(ctx, key, req)
//	if monobank.MayHaveBeenDone(err) {
//	    // Look for the payment first, then decide whether to repeat.
//	}
//
// Ask it of the error the method returned, not of an [*APIError] taken out with
// [errors.As], nor of a copy of its text. If you repeat the call yourself, keep
// the first error: a refusal of the repeat does not close it.
//
// It is true if any attempt of the call left the outcome open: its answer was
// lost, did not come in time, was a 408, a 5xx or a success status that was not
// expected, or cannot be used. So it is true also when a later attempt got a
// plain refusal, such as a 400, no connection, or was not made because the
// context ended or the limiter failed. RevokeConsent and CancelPayment of package
// openbanking read the state back after such a refusal, and if that shows that
// nothing was changed, it is false. It is true for every error that wraps
// ErrOutcomeUnknown of package business or openbanking or is an
// openbanking.AcceptedError, and for an installment.ErrIncompleteResponse of a
// call that creates or changes something.
//
// It is false for nil, for a call that only reads, for a refusal (a 4xx but 408)
// if no earlier attempt left the outcome open, for arguments that a method
// refuses by itself, and whenever [NotSent] is true. For a request of your own
// sent with [Client.Do] the method decides: GET (an empty Method too), HEAD and
// OPTIONS only read, any other method changes something, a POST that you know to
// read included.
//
// An error keeps the answer when it is wrapped or joined with others; one that is
// true is enough then. A method that makes several requests returns the error of
// one of them, and the answer is about that one. The SDK knows of its own
// attempts only: if a retry layer of yours repeats requests, a refusal does not
// close the ones before it. For AdoptExisting of package webhook/relay it is true
// when the text says that the result is unknown; that error hides its cause, so
// [NotSent] is false for every error of it.
func MayHaveBeenDone(err error) bool { return notsent.IsOpen(err) }
