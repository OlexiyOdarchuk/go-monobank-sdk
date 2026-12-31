// Package nofield has the error for a response with an expected status
// that lacks what the call was made for: a JSON null, or an object without
// the id.
package nofield

import (
	"encoding/json"
	"errors"
	"slices"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

// Error is the whole message. It wraps [monobank.ErrEmptyResponse] without
// repeating its text, because the response may have a body.
type Error string

func (e Error) Error() string { return string(e) }

func (Error) Unwrap() error { return monobank.ErrEmptyResponse }

// Beside decodes into out what stands beside the errCode, the errorCode or the
// errorDescription in the answer of err, a refusal although its status is the
// one of a success: a write may have made something, and its id is there. A field that cannot be read does not take
// it away. It reports whether err is such an error.
func Beside(err error, out any) bool {
	var refused *monobank.APIError
	if !errors.As(err, &refused) || !slices.Contains(refused.ExpectedStatusCodes, refused.StatusCode) ||
		lenient.ReadFailure(refused.Body) == (lenient.Failure{}) {
		return false
	}
	_ = json.Unmarshal(refused.Body, out)

	return true
}
