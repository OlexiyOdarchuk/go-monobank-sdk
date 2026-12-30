// Package jsonfield decodes JSON with errors that name the field that could
// not be read and never its value: the bank's answers and callbacks hold
// personal data, and error text ends up in logs.
package jsonfield

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// Unmarshal is [json.Unmarshal] with the errors of [Explain].
func Unmarshal(data []byte, out any) error {
	err := json.Unmarshal(data, out)
	if err == nil {
		return nil
	}

	return Explain(err, data, reflect.TypeOf(out))
}

// decodeError is an error of encoding/json with a text of this package.
type decodeError struct {
	msg string
	err error
}

func (e *decodeError) Error() string { return e.msg }
func (e *decodeError) Unwrap() error { return e.err }

// Explain returns err, which decoding data into a value of type t gave, with
// the path of the field and without the value, at every level of its chain.
// A [*json.UnmarshalTypeError], a [*json.SyntaxError] and a
// [*time.ParseError] can still be found with errors.As, the first and the
// last without the value; so can the error of a type that decodes itself, if
// its own text does not repeat the value.
func Explain(err error, data []byte, t reflect.Type) error {
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return &decodeError{msg: fmt.Sprintf("not JSON (offset %d)", se.Offset), err: se}
	}
	if _, ok := errors.AsType[*json.InvalidUnmarshalError](err); ok {
		return err // a mistake in the call; there is no type to look at
	}
	// encoding/json does not name the field that an UnmarshalJSON failed for,
	// or not in every Go version, so the field is looked for here.
	path, value, cause := unreadable(data, t)
	if cause == nil { // in a repeated key, of which unreadable sees one value
		return &decodeError{msg: "a field has a value of another type", err: withoutValue(err)}
	}
	te, ok := errors.AsType[*json.UnmarshalTypeError](cause)
	if ok {
		clean := *withoutValue(te).(*json.UnmarshalTypeError) //nolint:errorlint,forcetypeassert // the type is kept
		clean.Field = listIndex.ReplaceAllString(path, "")    // as encoding/json writes it
		switch {
		case path != "":
			return &decodeError{msg: fmt.Sprintf("field %q is not %s", path, wanted(te.Type)), err: &clean}
		case wanted(te.Type) == object:
			return &decodeError{msg: "not a JSON object", err: &clean}
		default:
			return &decodeError{msg: "not " + wanted(te.Type), err: &clean}
		}
	}
	name := "the value"
	if path != "" {
		name = fmt.Sprintf("field %q", path)
	}
	if pe, ok := errors.AsType[*time.ParseError](cause); ok {
		return &decodeError{msg: name + " is not a date", err: withoutValue(pe)}
	}
	cause = redact.Error(cause, maskOf(value))
	if path == "" {
		return cause
	}

	return fmt.Errorf("%s: %w", name, cause)
}

// withoutValue returns a copy of the first error in err's chain that keeps
// the value in a field, without it, and nil if there is none.
func withoutValue(err error) error {
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		clean := *te
		// Value is "number 3.5" for a number that does not fit the type.
		clean.Value, _, _ = strings.Cut(te.Value, " ")
		clean.Field = ""

		return &clean
	}
	if pe, ok := errors.AsType[*time.ParseError](err); ok {
		return &time.ParseError{Layout: pe.Layout, Message: ": not a date"}
	}

	return nil
}

// maskOf returns a function that hides every text and number of value in the
// text of an error, on its own or in quotes.
func maskOf(value []byte) func(string) string {
	var pairs []string
	hide := func(s string) {
		const mask = redact.Mask
		pairs = append(pairs, strconv.Quote(strconv.Quote(s)), strconv.Quote(mask), strconv.Quote(s), strconv.Quote(mask))
		if len(s) >= 4 { // a shorter one matches too much unrelated text
			pairs = append(pairs, s, mask)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(value))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case string:
			hide(v)
		case json.Number:
			hide(v.String())
		}
	}

	return strings.NewReplacer(pairs...).Replace
}

var listIndex = regexp.MustCompile(`\[\d+\]`)

const object = "an object"

// wanted names what a field of type t is read from.
func wanted(t reflect.Type) string {
	if t == nil {
		return object
	}
	switch t.Kind() {
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Slice, reflect.Array:
		return "a list"
	default:
		return object
	}
}

// unreadable finds the first part of data, JSON for a value of type t, that
// does not decode, and returns its path, "orders[2].commission" for example,
// its JSON and the error it gives. The path is empty for data itself. The
// error is nil when everything decodes.
func unreadable(data json.RawMessage, t reflect.Type) (path string, value json.RawMessage, err error) {
	if t.Kind() == reflect.Pointer {
		return unreadable(data, t.Elem())
	}
	leaf := reflect.PointerTo(t).Implements(reflect.TypeFor[json.Unmarshaler]())
	switch {
	case !leaf && t.Kind() == reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(data, &items) != nil {
			break
		}
		for i, item := range items {
			if path, value, err = unreadable(item, t.Elem()); err != nil {
				return joinPath("["+strconv.Itoa(i)+"]", path), value, err
			}
		}

		return "", nil, nil
	case !leaf && t.Kind() == reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) != nil {
			break
		}
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if name == "" && f.Anonymous {
				if path, value, err = unreadable(data, f.Type); err != nil {
					return path, value, err
				}

				continue
			}
			if name == "" {
				name = f.Name
			}
			for key, v := range fields {
				// encoding/json ignores the case too.
				if !f.IsExported() || !strings.EqualFold(key, name) {
					continue
				}
				if path, value, err = unreadable(v, f.Type); err != nil {
					return joinPath(name, path), value, err
				}
			}
		}

		return "", nil, nil
	}
	decode := func(data json.RawMessage) error { return json.Unmarshal(data, reflect.New(t).Interface()) }
	err = decode(data)
	if err != nil && leaf && len(data) <= maxProbed {
		path, data = probe(data, err.Error(), decode)
	}

	return path, data, err
}

// maxProbed bounds what [probe] decodes again and again.
const maxProbed = 64 << 10

// probe finds the part of data that decode refuses with the text refused: the
// one without which the error is another or none. It is for a type that
// decodes itself, whose fields cannot be read from the type: what
// encoding/json says of the field in it depends on the Go version.
func probe(data json.RawMessage, refused string, decode func(json.RawMessage) error) (path string, value json.RawMessage) {
	guilty := func(without any, with func(json.RawMessage) any, name string, part json.RawMessage) bool {
		rest, err := json.Marshal(without)
		if err != nil {
			return false
		}
		if err := decode(rest); err != nil && err.Error() == refused {
			return false
		}
		path, value = probe(part, refused, func(part json.RawMessage) error {
			whole, err := json.Marshal(with(part))
			if err != nil {
				return err
			}

			return decode(whole)
		})
		path = joinPath(name, path)

		return true
	}
	var fields map[string]json.RawMessage
	var items []json.RawMessage
	switch {
	case json.Unmarshal(data, &fields) == nil:
		for _, key := range slices.Sorted(maps.Keys(fields)) {
			without := maps.Clone(fields)
			delete(without, key)
			with := func(part json.RawMessage) any {
				whole := maps.Clone(fields)
				whole[key] = part

				return whole
			}
			if guilty(without, with, key, fields[key]) {
				return path, value
			}
		}
	case json.Unmarshal(data, &items) == nil:
		for i := range items {
			with := func(part json.RawMessage) any {
				whole := slices.Clone(items)
				whole[i] = part

				return whole
			}
			// null and not without it: Go 1.27 has the index in the text.
			if guilty(with(json.RawMessage("null")), with, "["+strconv.Itoa(i)+"]", items[i]) {
				return path, value
			}
		}
	}

	return "", data
}

func joinPath(first, rest string) string {
	if rest == "" || rest[0] == '[' {
		return first + rest
	}

	return first + "." + rest
}
