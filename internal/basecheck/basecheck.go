// Package basecheck lets a method refuse the base URL of its client, which
// only the root client knows, before anything is sent.
package basecheck

import (
	"context"
	"net/url"
)

type key struct{}

// With returns a context whose call fails with the error of check for the
// client's base URL.
func With(ctx context.Context, check func(base *url.URL) error) context.Context {
	return context.WithValue(ctx, key{}, check)
}

// Check runs the function of [With], if there is one.
func Check(ctx context.Context, base *url.URL) error {
	if check, ok := ctx.Value(key{}).(func(*url.URL) error); ok {
		return check(base)
	}

	return nil
}
