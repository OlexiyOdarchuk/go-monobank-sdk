// Package readpost marks a POST that the bank confirms is read-only.
package readpost

import (
	"context"
	"net/http"
)

type key struct{}

// Mark limits the exception to this request. A hook may use its context
// for an unrelated write, which must keep the ordinary retry policy.
func Mark(req *http.Request) {
	*req = *req.WithContext(context.WithValue(req.Context(), key{}, req))
}

// Is reports whether this is the marked read.
func Is(req *http.Request) bool {
	return req.Method == http.MethodPost && req.Context().Value(key{}) == req
}
