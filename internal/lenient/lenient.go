// Package lenient reads a JSON field that the API documents as a string
// without failing when the bank sends another type. [Text] is for error
// bodies, where a decoding error would also cost the caller the fields
// beside it, and [Answer] for the optional fields of any answer.
package lenient

import (
	"bytes"
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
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
// for it: errCode (acquiring, a relay), errorCode (corp-api) and
// errorDescription (personal, corporate, corp-api).
type Failure struct{ ErrCode, ErrorCode, ErrorDescription Field }

// Field is one of them. The zero Field says nothing: it was absent, null, a
// blank string, false, or a list or an object of nothing but these.
type Field struct {
	// Text is a string as it came or a number as it was written, 0 too.
	Text string
	// Set says that there is a value. Without a Text it is of another type.
	Set bool
}

// UnmarshalJSON never fails, as that of [Text]. Of a repeated key, for which
// encoding/json calls it again, the last value that is filled counts: an empty
// one beside a code does not make a refusal a success.
func (f *Field) UnmarshalJSON(data []byte) error {
	var t Text
	_ = t.UnmarshalJSON(data)
	switch {
	case strings.TrimSpace(string(t)) != "":
		*f = Field{Text: string(t), Set: true}
	case len(data) > 0 && !emptyValue(json.NewDecoder(bytes.NewReader(data)), data, 0, true):
		*f = Field{Set: true}
	}

	return nil
}

// Fields gives each of them that is set, under its name in the JSON.
func (f Failure) Fields(yield func(string, Field) bool) {
	for _, at := range [...]struct {
		name  string
		field Field
	}{{"errorCode", f.ErrorCode}, {"errCode", f.ErrCode}, {"errorDescription", f.ErrorDescription}} {
		if at.field.Set && !yield(at.name, at.field) {
			return
		}
	}
}

// Code returns the first code that is filled: errorCode, else errCode.
func (f Failure) Code() string { return cmp.Or(f.ErrorCode.Text, f.ErrCode.Text) }

// String returns the name and the text of the first field that has one, in a
// form for the text of an error, else the name alone of the first that is set:
// its value is not shown. It is "" if none is.
func (f Failure) String() string {
	first := ""
	for name, field := range f.Fields {
		if field.Text != "" {
			return name + " " + banktext.Line(strings.TrimSpace(field.Text))
		}
		first = cmp.Or(first, name)
	}

	return first
}

// ReadFailure returns the Failure of body, an empty one if body is not one JSON
// object.
func ReadFailure(body []byte) Failure {
	var f Failure
	if json.Unmarshal(body, &f) != nil {
		return Failure{}
	}

	return f
}

// field returns the one that encoding/json reads name into, nil if none.
func (f *Failure) field(name string) *Field {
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

const space = " \t\r\n"

// Refusal reports whether body is one JSON object with a [Failure] and nothing
// else to read. Beside it may be the errText, a trace id, and keys with no value
// but empty ones at any depth: null, a blank string, and a list or an object of
// these, and the keys in also. It stops at the first other key with a value, so a
// long answer costs nothing.
func Refusal(body []byte, also ...string) bool {
	if b := bytes.TrimLeft(body, space); len(b) == 0 || b[0] != '{' {
		return false // not decoded: a list or a string may be long
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return false
	}
	var failure Failure
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false
		}
		name, _ := key.(string)
		field := failure.field(name)
		if field != nil || strings.EqualFold(name, "errText") || isTraceID(name) || isOneOf(name, also) {
			var value json.RawMessage
			if dec.Decode(&value) != nil {
				return false
			}
			if field != nil {
				_ = field.UnmarshalJSON(value) // it never fails
			}

			continue
		}
		if !emptyValue(dec, body, 0, false) {
			return false
		}
	}
	// The body is short here: it has no other values.
	return failure != (Failure{}) && json.Valid(body)
}

// CodeWithout reports whether body is one JSON object with one errCode, which
// is filled, and without a value in the field id: absent or empty. Of an errCode
// or an id that came twice it is not known which value counts.
func CodeWithout(body []byte, id string) bool {
	if ReadFailure(body).ErrCode == (Field{}) {
		return false // no object either
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	_, _ = dec.Token() // it is valid JSON
	codes, ids := 0, 0
	for dec.More() {
		key, _ := dec.Token()
		name, _ := key.(string)
		if strings.EqualFold(name, id) {
			if ids++; !emptyValue(dec, body, 0, false) {
				return false
			}

			continue
		}
		if strings.EqualFold(name, "errCode") {
			codes++
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return false
		}
	}

	return codes == 1 && ids <= 1
}

func isOneOf(name string, names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(name, n) })
}

// isTraceID reports whether name is traceId in one of its spellings.
func isTraceID(name string) bool {
	// ReplaceAll copies nothing when there is nothing to replace.
	return strings.EqualFold(strings.ReplaceAll(strings.ReplaceAll(name, "-", ""), "_", ""), "traceId")
}

// maxDepth is how deep encoding/json reads.
const maxDepth = 10_000

// emptyValue reads the next value of dec, a decoder of body, and reports
// whether it holds nothing. noFalse says that a false is nothing too.
func emptyValue(dec *json.Decoder, body []byte, depth int, noFalse bool) bool {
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
	case bool:
		return noFalse && !v
	case string:
		return strings.TrimSpace(v) == ""
	case json.Delim:
		for dec.More() {
			if v == '{' {
				if _, err := dec.Token(); err != nil { // the key
					return false
				}
			}
			if !emptyValue(dec, body, depth+1, noFalse) {
				return false
			}
		}
		_, err := dec.Token() // the closing bracket

		return err == nil
	default:
		return false
	}
}
