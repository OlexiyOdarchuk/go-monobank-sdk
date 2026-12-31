// Package lenient reads a JSON field that the API documents as a string
// without failing when the bank sends another type. It is for error
// bodies, where a decoding error would also cost the caller the fields
// beside it.
package lenient

import (
	"bytes"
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

// Refusal returns the errCode of a body that is one JSON object with an errCode
// and nothing else to read, "" for any other. Beside it may be the errText, a
// trace id, and keys with null, a blank string, an empty list or an empty
// object. It stops at the first key with a value, so a long answer costs
// nothing.
func Refusal(body []byte) string {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return ""
	}
	var code Text
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ""
		}
		name, _ := key.(string)
		isCode := strings.EqualFold(name, "errCode")
		if isCode || strings.EqualFold(name, "errText") || isTraceID(name) {
			var value json.RawMessage
			if dec.Decode(&value) != nil {
				return ""
			}
			if isCode {
				_ = code.UnmarshalJSON(value)
			}

			continue
		}
		if !emptyValue(dec) {
			return ""
		}
	}
	// The body is short here: it has no other values.
	if !json.Valid(body) {
		return ""
	}

	return strings.TrimSpace(string(code))
}

// isTraceID reports whether name is traceId in one of its spellings.
func isTraceID(name string) bool {
	return strings.EqualFold(strings.NewReplacer("-", "", "_", "").Replace(name), "traceId")
}

// emptyValue reads the next value of dec and reports whether it holds nothing.
func emptyValue(dec *json.Decoder) bool {
	value, err := dec.Token()
	if err != nil {
		return false
	}
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case json.Delim:
		if dec.More() {
			return false
		}
		_, err := dec.Token() // the closing bracket

		return err == nil
	default:
		return false
	}
}
