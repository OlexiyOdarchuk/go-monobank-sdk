// Package nofield has the error for a response with an expected status
// that lacks what the call was made for: a JSON null, or an object without
// the id.
package nofield

import (
	"errors"
	"slices"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

// Error is the whole message. It wraps [monobank.ErrEmptyResponse] without
// repeating its text, because the response may have a body.
type Error string

func (e Error) Error() string { return string(e) }

func (Error) Unwrap() error { return monobank.ErrEmptyResponse }

// Beside decodes into out what stands beside the errCode, the errorCode or the
// errorDescription in the answer of err, a refusal although its status is the
// one of a success: a write may have made something, and its id is there. A
// field that cannot be read, or came twice, does not take it away. It reports
// whether err is such an error, or one of a field that came twice: then out has
// the others already, see [lenient.Unmarshal].
func Beside(err error, out any) bool {
	if _, ok := errors.AsType[lenient.RepeatedError](err); ok {
		return true
	}
	var refused *monobank.APIError
	if !errors.As(err, &refused) || !slices.Contains(refused.ExpectedStatusCodes, refused.StatusCode) ||
		lenient.ReadFailure(jsonfield.WithoutMark(refused.Body)) == (lenient.Failure{}) {
		return false
	}
	lenient.Fill(jsonfield.WithoutMark(refused.Body), out)

	return true
}
