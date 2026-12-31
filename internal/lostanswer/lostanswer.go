// Package lostanswer marks a request that changes something and may be repeated
// after an attempt that got no answer: the SDK knows what a 404 on the repeat
// means (package repeated), so a change made by the lost attempt is not
// reported as a failure.
package lostanswer

import (
	"context"
	"net/http"
)

type key struct{}

// Mark marks this request. A hook may use its context for another one, which
// must keep the ordinary retry policy.
func Mark(req *http.Request) {
	*req = *req.WithContext(context.WithValue(req.Context(), key{}, req))
}

// MayRepeat reports whether this is the marked request.
func MayRepeat(req *http.Request) bool { return req.Context().Value(key{}) == req }
