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
	"sort"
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
	if namesField(cause) && path == "" {
		return cause
	}
	cause = redact.Error(cause, maskOf(value))
	if path == "" {
		return cause
	}

	return fmt.Errorf("%s: %w", name, cause)
}

// namesField reports whether the type that decodes itself says in its error
// where the fault is, by a method NamesField, and so without a value.
func namesField(err error) bool {
	_, ok := errors.AsType[interface {
		error
		NamesField()
	}](err)

	return ok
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
	if err == nil || !leaf {
		return "", data, err
	}
	if namesField(err) {
		return "", data, err
	}
	p := prober{refused: err.Error(), left: maxProbes}
	path, data = p.probe(data, decode)

	return path, data, err
}

// maxProbes is how many times [prober] decodes a value at most. Each time
// may cost as much as the whole answer.
const maxProbes = 200

// prober finds the part of a value that decoding refuses with the text
// refused. It is for a type that decodes itself, whose fields cannot be read
// from the type: what encoding/json says of the field in it depends on the Go
// version. When left runs out, it stops at what it has found.
type prober struct {
	refused string
	left    int
}

// refuses reports whether decode gives the error looked for.
func (p *prober) refuses(decode func(json.RawMessage) error, whole any) bool {
	if p.left <= 0 {
		return false
	}
	p.left--
	data, err := json.Marshal(whole)
	if err != nil {
		return false
	}
	err = decode(data)

	return err != nil && err.Error() == p.refused
}

// probe returns the path of the guilty part of data and its JSON, or no path
// and data when no part can be told.
func (p *prober) probe(data json.RawMessage, decode func(json.RawMessage) error) (path string, value json.RawMessage) {
	var name string
	var with func(json.RawMessage) any
	var part json.RawMessage
	var fields map[string]json.RawMessage
	var items []json.RawMessage
	switch {
	case json.Unmarshal(data, &fields) == nil:
		name, with = p.field(fields, decode)
		part = fields[name]
	case json.Unmarshal(data, &items) == nil:
		var i int
		i, with = p.item(items, decode)
		if with != nil {
			name, part = "["+strconv.Itoa(i)+"]", items[i]
		}
	}
	if with == nil {
		return "", data
	}
	path, value = p.probe(part, func(part json.RawMessage) error {
		whole, err := json.Marshal(with(part))
		if err != nil {
			return err
		}

		return decode(whole)
	})

	return joinPath(name, path), value
}

// field finds the key without which the error is another one or none, and
// returns how to put another value there. The function is nil if there is no
// such key.
func (p *prober) field(fields map[string]json.RawMessage, decode func(json.RawMessage) error) (string, func(json.RawMessage) any) {
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if p.left <= 0 {
			break
		}
		without := maps.Clone(fields)
		delete(without, key)
		if p.refuses(decode, without) {
			continue
		}

		return key, func(part json.RawMessage) any {
			whole := maps.Clone(fields)
			whole[key] = part

			return whole
		}
	}

	return "", nil
}

// item finds the first guilty item by halves: the error comes from it as soon
// as it is among the items that are left as they are, with null for the rest.
// null and not a shorter list, because Go 1.27 has the index in the text.
func (p *prober) item(items []json.RawMessage, decode func(json.RawMessage) error) (int, func(json.RawMessage) any) {
	nulls := make([]json.RawMessage, len(items))
	for i := range nulls {
		nulls[i] = json.RawMessage("null")
	}
	i := sort.Search(len(items), func(i int) bool {
		return p.refuses(decode, slices.Concat(items[:i+1], nulls[i+1:]))
	})
	if i == len(items) {
		return 0, nil
	}
	// The items before it are left out from here on, unless null is no better.
	for _, before := range [][]json.RawMessage{nulls[:i], items[:i]} {
		with := func(part json.RawMessage) any {
			return slices.Concat(before, []json.RawMessage{part}, nulls[i+1:])
		}
		if p.refuses(decode, with(items[i])) && !p.refuses(decode, with(nulls[i])) {
			return i, with
		}
	}

	return 0, nil
}

func joinPath(first, rest string) string {
	if rest == "" || rest[0] == '[' {
		return first + rest
	}

	return first + "." + rest
}
