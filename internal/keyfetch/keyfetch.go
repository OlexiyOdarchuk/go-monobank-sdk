// Package keyfetch marks the request a webhook handler makes to load the key
// it verifies deliveries with, so that the root client sends it outside its
// rate limiter.
package keyfetch

import (
	"context"
	"net/http"
)

type (
	fetching struct{}
	key      struct{}
)

// With returns the context of a handler's key fetch.
func With(ctx context.Context) context.Context {
	return context.WithValue(ctx, fetching{}, true)
}

// Bind marks req when its context is one of [With]. Only the methods that
// load a key call it: a provider of the application can send other requests
// with the same context, and those wait for the limiter.
func Bind(req *http.Request) {
	if on, _ := req.Context().Value(fetching{}).(bool); on {
		*req = *req.WithContext(context.WithValue(req.Context(), key{}, req))
	}
}

// Is reports whether this very request was marked.
func Is(req *http.Request) bool { return req.Context().Value(key{}) == req }
