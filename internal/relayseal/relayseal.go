// Package relayseal holds what the webhook and webhook/relay packages share
// about webhook.Relay and nothing outside this module can name.
//
// Seal seals the interface: only a package of this module can name it, so
// only this module can implement Relay. Unsealing it later breaks nobody;
// sealing it later would.
//
// BodyChecker is what webhook.NewHandler asks of a relay that keeps events.
//
// Temporary marks an error of Relay.Forward that the handler answers 503.
//
// Repeat marks a call of Relay.Forward for an event the handler has processed.
package relayseal

import "context"

type repeatKey struct{}

// Repeat returns ctx for a call of Forward with an event that the handler has
// processed before. The relay passes on only one that it did not pass on then
// because of its counter of relays, and drops any other.
func Repeat(ctx context.Context) context.Context {
	return context.WithValue(ctx, repeatKey{}, true)
}

// IsRepeat reports whether ctx is of Repeat.
func IsRepeat(ctx context.Context) bool { return ctx.Value(repeatKey{}) != nil }

// Seal is the parameter of webhook.Relay's Sealed method.
type Seal struct{}

// BodyChecker is a relay whose options depend on the largest body the
// webhook handler lets through. It is apart from webhook.Relay, whose
// public description does not need it.
type BodyChecker interface {
	// CheckMaxBody returns an error when the relay cannot keep an event
	// of n bytes.
	CheckMaxBody(_ Seal, n int64) error
}

// Temporary wraps an error of Forward that a later try can mend, such as a
// failing store of relay.Options.Record or the end of the context while
// Forward waits for a concurrent delivery of the same event, so the webhook
// handler answers 503 and not 500. It is internal so that the public API does not grow for it;
// the wrapped error stays reachable through errors.Is and errors.As, and
// Error is its text.
type Temporary struct{ Err error }

// Error returns the text of the wrapped error.
func (e *Temporary) Error() string { return e.Err.Error() }

// Unwrap returns the wrapped error.
func (e *Temporary) Unwrap() error { return e.Err }
