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
	if ctx == nil {
		return nil // net/http refuses it with an error
	}

	return context.WithValue(ctx, key{}, check)
}

// From returns the check of [With], or nil.
func From(ctx context.Context) func(base *url.URL) error {
	check, _ := ctx.Value(key{}).(func(*url.URL) error)

	return check
}
