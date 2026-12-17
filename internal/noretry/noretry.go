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
package noretry

import "context"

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
