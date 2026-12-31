// Package limitkey supplies default limiter buckets for SDK routes.
// An explicit key from the caller always takes precedence.
package limitkey

import "context"

type route struct{}

// With returns a context carrying the route's default key. A nil ctx stays nil:
// net/http refuses it with an error.
func With(ctx context.Context, key string) context.Context {
	if ctx == nil {
		return nil
	}

	return context.WithValue(ctx, route{}, key)
}

// From returns the route key or the shared empty key.
func From(ctx context.Context) string {
	key, _ := ctx.Value(route{}).(string)
	return key
}
