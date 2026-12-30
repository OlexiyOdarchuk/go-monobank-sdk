// Package nofield has the error for a response with an expected status
// that lacks what the call was made for: a JSON null, or an object without
// the id.
package nofield

import monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"

// Error is the whole message. It wraps [monobank.ErrEmptyResponse] without
// repeating its text, because the response may have a body.
type Error string

func (e Error) Error() string { return string(e) }

func (Error) Unwrap() error { return monobank.ErrEmptyResponse }
