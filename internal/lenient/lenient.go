// Package lenient reads a JSON field that the API documents as a string
// without failing when the bank sends another type. [Text] is for error
// bodies, where a decoding error would also cost the caller the fields
// beside it, and [Answer] for the optional fields of any answer.
package lenient

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"unicode/utf8"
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

// Failure is what an answer says of an error, in the fields that the APIs have
// for it, without the spaces around: errCode (acquiring, a relay), errorCode
// (corp-api) and errorDescription (personal, corporate, corp-api). A code is
// read as [Text] is; a description that is no text is none.
type Failure struct{ ErrCode, ErrorCode, ErrorDescription string }

// Fields gives each of them that is not blank, under its name in the JSON.
func (f Failure) Fields(yield func(name, value string) bool) {
	for _, field := range [...][2]string{
		{"errCode", f.ErrCode}, {"errorCode", f.ErrorCode}, {"errorDescription", f.ErrorDescription},
	} {
		if field[1] != "" && !yield(field[0], field[1]) {
			return
		}
	}
}

// First returns the first of [Failure.Fields], "" if there is none.
func (f Failure) First() (name, value string) {
	for name, value := range f.Fields {
		return name, value
	}

	return "", ""
}

// ReadFailure returns the Failure of body, an empty one if body is not one JSON
// object.
func ReadFailure(body []byte) Failure {
	var answer failureFields
	if json.Unmarshal(body, &answer) != nil {
		return Failure{}
	}

	return answer.failure()
}

type failureFields struct {
	ErrCode          Text        `json:"errCode"`
	ErrorCode        Text        `json:"errorCode"`
	ErrorDescription description `json:"errorDescription"`
}

func (f failureFields) failure() Failure {
	return Failure{
		ErrCode: strings.TrimSpace(string(f.ErrCode)), ErrorCode: strings.TrimSpace(string(f.ErrorCode)),
		ErrorDescription: strings.TrimSpace(string(f.ErrorDescription)),
	}
}

// field returns the one that encoding/json reads name into, nil if none.
func (f *failureFields) field(name string) json.Unmarshaler {
	switch {
	case strings.EqualFold(name, "errCode"):
		return &f.ErrCode
	case strings.EqualFold(name, "errorCode"):
		return &f.ErrorCode
	case strings.EqualFold(name, "errorDescription"):
		return &f.ErrorDescription
	default:
		return nil
	}
}

// description is a JSON string, empty for any other type.
type description string

func (d *description) UnmarshalJSON(data []byte) error {
	var s string
	_ = json.Unmarshal(data, &s)
	*d = description(s)

	return nil
}

const space = " \t\r\n"

// Refusal returns the first field of the [Failure] of a body that is one JSON
// object with a Failure and nothing else to read, "" for any other. Beside it may be the errText, a
// trace id, and keys with no value but empty ones at any depth: null, a blank
// string, and a list or an object of these. It stops at the first key with a
// value, so a long answer costs nothing.
func Refusal(body []byte) string {
	if b := bytes.TrimLeft(body, space); len(b) == 0 || b[0] != '{' {
		return "" // not decoded: a list or a string may be long
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return ""
	}
	var failure failureFields
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ""
		}
		name, _ := key.(string)
		field := failure.field(name)
		if field != nil || strings.EqualFold(name, "errText") || isTraceID(name) {
			var value json.RawMessage
			if dec.Decode(&value) != nil {
				return ""
			}
			if field != nil {
				_ = field.UnmarshalJSON(value) // it never fails
			}

			continue
		}
		if !emptyValue(dec, body, 0) {
			return ""
		}
	}
	// The body is short here: it has no other values.
	if !json.Valid(body) {
		return ""
	}

	_, value := failure.failure().First()

	return value
}

// isTraceID reports whether name is traceId in one of its spellings.
func isTraceID(name string) bool {
	// ReplaceAll copies nothing when there is nothing to replace.
	return strings.EqualFold(strings.ReplaceAll(strings.ReplaceAll(name, "-", ""), "_", ""), "traceId")
}

// maxDepth is how deep encoding/json reads.
const maxDepth = 10_000

// emptyValue reads the next value of dec, a decoder of body, and reports
// whether it holds nothing.
func emptyValue(dec *json.Decoder, body []byte, depth int) bool {
	// A string is known by its first character, so a long one is not decoded.
	next := bytes.TrimLeft(body[dec.InputOffset():], space+":,")
	if len(next) > 1 && next[0] == '"' && !bytes.ContainsRune([]byte(space+`"\`), rune(next[1])) && next[1] < utf8.RuneSelf {
		return false
	}
	value, err := dec.Token()
	if err != nil || depth > maxDepth {
		return false
	}
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case json.Delim:
		for dec.More() {
			if v == '{' {
				if _, err := dec.Token(); err != nil { // the key
					return false
				}
			}
			if !emptyValue(dec, body, depth+1) {
				return false
			}
		}
		_, err := dec.Token() // the closing bracket

		return err == nil
	default:
		return false
	}
}
