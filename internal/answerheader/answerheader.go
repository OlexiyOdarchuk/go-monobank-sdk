// Package answerheader hands the headers of an answer to the call that asked
// for them. They go through the context of that call, so calls that run at
// the same time do not see each other's.
package answerheader

import (
	"context"
	"net/http"
)

type key struct{}

// Capture returns a context whose call copies the headers of its answer into
// h, once the answer has an expected status.
func Capture(ctx context.Context, h *http.Header) context.Context {
	return context.WithValue(ctx, key{}, h)
}

// From returns the destination of [Capture], or nil.
func From(ctx context.Context) *http.Header {
	h, _ := ctx.Value(key{}).(*http.Header)

	return h
}
