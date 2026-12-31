// Package lenient reads a JSON field that the API documents as a string
// without failing when the bank sends another type. It is for error
// bodies, where a decoding error would also cost the caller the fields
// beside it.
package lenient

import (
	"encoding/json"
	"reflect"
	"strings"
)

// Text is a string field read whatever its JSON type. The error bodies
// of the APIs document a string for their code, or no such field at all,
// and one of another type is not worth refusing the whole body for.
type Text string

// ReadsAs says which type a report of undocumented behaviour gives.
func (*Text) ReadsAs() reflect.Type { return reflect.TypeFor[string]() }

// UnmarshalJSON keeps a string as it is and a number as the text it was
// written with. null, an object, an array and a boolean are no text, so
// they leave the value empty. It never fails, so the other fields of the
// body are still read; encoding/json calls it for each occurrence of a
// repeated key and each call replaces the value, so the last occurrence
// decides. That holds for null too, which leaves a plain string field as
// it was but empties this one.
func (t *Text) UnmarshalJSON(data []byte) error {
	*t = ""
	if len(data) == 0 {
		return nil
	}
	switch b := data[0]; {
	case b == '"':
		var s string
		if json.Unmarshal(data, &s) == nil {
			*t = Text(s)
		}
	case b == '-' || (b >= '0' && b <= '9'):
		*t = Text(data)
	}

	return nil
}

// ErrCode returns the errCode of body, "" if body is not one JSON object with
// a code that says anything.
func ErrCode(body []byte) string {
	var answer struct {
		ErrCode Text `json:"errCode"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return ""
	}

	return strings.TrimSpace(string(answer.ErrCode))
}
