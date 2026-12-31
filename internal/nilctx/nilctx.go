// Package nilctx answers a nil context, a mistake of the caller, with an error
// where the SDK uses the context before it makes a request.
package nilctx

import (
	"context"
	"errors"
)

// errNil has the text of a method that goes straight to its request, where
// http.NewRequestWithContext refuses a nil context.
var errNil = errors.New("create request: net/http: nil Context")

// Err is ctx.Err(), and for a nil ctx an error too.
func Err(ctx context.Context) error {
	if ctx == nil {
		return errNil
	}

	return ctx.Err()
}
