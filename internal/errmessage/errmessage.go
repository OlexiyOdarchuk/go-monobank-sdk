// Package errmessage tells the root client how an API spells the message of
// its error bodies, for an API whose form the root client does not know. It
// goes in the context of one call.
package errmessage

import "context"

// Reader returns the code and the text of the message in an error body, each
// empty when the body has none.
type Reader func(body []byte) (code, text string)

type key struct{}

// With returns a context whose call gets the code and the text of its error
// from read. The text of that error is then made of these two and never of
// the body.
func With(ctx context.Context, read Reader) context.Context {
	return context.WithValue(ctx, key{}, read)
}

// From returns the reader of [With], or nil.
func From(ctx context.Context) Reader {
	read, _ := ctx.Value(key{}).(Reader)

	return read
}
