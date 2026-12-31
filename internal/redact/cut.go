package redact

import (
	"errors"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
)

// Cut returns err, a failure of the transport, with a text that is not much
// longer than that of an error of the bank: net/http quotes in it what the
// server sent. [errors.Is] and [errors.As] find what they found before. A
// *url.Error stays one, with its Err cut.
func Cut(err error) error {
	short, _ := cut(err)

	return short
}

// cut is [Cut]; changed says whether it is another error than err.
func cut(err error) (short error, changed bool) {
	if ue, ok := urlError(err); ok {
		inner, changed := cut(ue.Err)
		if !changed {
			return err, false
		}

		return &url.Error{Op: ue.Op, URL: ue.URL, Err: inner}, true
	}
	if err == nil {
		return nil, false
	}
	text, ok := protect(err.Error)
	if s := banktext.Short(text); ok && s != text {
		return &cutError{scrubbedBase{msg: s, orig: err}}, true
	}

	return err, false
}

// cutError is orig with a shorter text. It has no Unwrap, because the errors
// inside are as long, and error trackers print each one.
type cutError struct{ scrubbedBase }

func (e *cutError) Is(target error) bool { return errors.Is(e.orig, target) }
func (e *cutError) As(target any) bool   { return errors.As(e.orig, target) }
