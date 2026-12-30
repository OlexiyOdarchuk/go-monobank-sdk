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

// Record copies h for the caller of [Capture], if there is one.
func Record(ctx context.Context, h http.Header) {
	if to, ok := ctx.Value(key{}).(*http.Header); ok {
		*to = h.Clone()
	}
}
