// Package reqtext refuses text that is not UTF-8 in a request to the bank.
//
// encoding/json writes a byte that is not UTF-8 as U+FFFD and gives no error,
// so a name in windows-1251 would reach the bank changed, and two references of
// the same length could become equal.
package reqtext

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// refusal names the field and never its value.
type refusal struct {
	text string
	is   error
}

func (e *refusal) Error() string { return e.text }

func (e *refusal) Unwrap() error { return e.is }

func refuse(field, pkg string, is error) error {
	return &refusal{text: pkg + ": " + field + " is not valid UTF-8", is: is}
}

// Marshal is [json.Marshal] that refuses text that is not UTF-8 at any depth,
// map keys included. The error starts with pkg, names the field as the JSON does
// and wraps is, the package's error for a bad request, if it is not nil.
//
// What an encoder of the caller's own wrote, a [json.RawMessage] too, is
// checked as bytes: a U+FFFD that it put there itself is sent. A []byte is sent
// as base64 and may hold anything. In an interface the value it holds is
// checked.
//
// Beside a U+FFFD of the caller's own, a field that encoding/json leaves out is
// checked too, so its bad text is an error although it would not be sent: one
// shadowed by another field, one left out by omitzero, and an embedded value of
// an unexported type that is not a struct. No request of the SDK has these.
func Marshal(in any, pkg string, is error) ([]byte, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("%s: marshal: %w", pkg, err)
	}
	// Only a body with one of these can have had such text: the search costs
	// next to nothing, the walk uses reflection. The U+FFFD can also be the
	// caller's own, so the walk decides.
	whole := utf8.Valid(body)
	if whole && !bytes.Contains(body, []byte(`\ufffd`)) && !bytes.Contains(body, []byte("\ufffd")) {
		return body, nil
	}
	if field, bad := find(reflect.ValueOf(in)); bad {
		if field == "" || field[0] == ' ' {
			field = "the request" + field
		}

		return nil, refuse(field, pkg, is)
	}
	if !whole {
		return nil, refuse("the request", pkg, is)
	}

	return body, nil
}

// String refuses the text s of field.
func String(s, field, pkg string, is error) error {
	if utf8.ValidString(s) {
		return nil
	}

	return refuse(field, pkg, is)
}

// URL refuses u if an escaped part of its path or its query is not UTF-8.
func URL(u *url.URL, pkg string, is error) error {
	if !utf8.ValidString(u.Path) {
		return refuse("an identifier in the path", pkg, is)
	}
	if !strings.Contains(u.RawQuery, "%") {
		return nil
	}
	q := u.Query()
	names := make([]string, 0, len(q))
	for name := range q {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !utf8.ValidString(name) {
			return refuse("a name in the query", pkg, is)
		}
		if slices.ContainsFunc(q[name], func(v string) bool { return !utf8.ValidString(v) }) {
			return refuse(name, pkg, is)
		}
	}

	return nil
}

// find returns the first field of v, as encoding/json goes through it, whose
// text is not UTF-8. v was encoded without an error, so it has no cycle.
func find(v reflect.Value) (field string, bad bool) {
	if !v.IsValid() {
		return "", false
	}
	if text, own := encoded(v); own {
		return "", !utf8.Valid(text)
	}
	switch v.Kind() {
	case reflect.String:
		return "", !utf8.ValidString(v.String())
	case reflect.Pointer, reflect.Interface:
		return find(v.Elem())
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && isBase64(v.Type().Elem()) {
			return "", false
		}
		for i := range v.Len() {
			if inner, bad := find(v.Index(i)); bad {
				return join("["+strconv.Itoa(i)+"]", inner), true
			}
		}
	case reflect.Map:
		return findInMap(v)
	case reflect.Struct:
		return findInStruct(v)
	}

	return "", false
}

// isBase64 reports whether a slice of elem is written as base64: bytes without
// an encoder of their own.
func isBase64(elem reflect.Type) bool {
	p := reflect.PointerTo(elem)

	return elem.Kind() == reflect.Uint8 && !p.Implements(reflect.TypeFor[json.Marshaler]()) &&
		!p.Implements(reflect.TypeFor[encoding.TextMarshaler]())
}

func findInStruct(v reflect.Value) (field string, bad bool) {
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if (!f.IsExported() && !f.Anonymous) || f.Tag.Get("json") == "-" {
			continue
		}
		inner, bad := find(v.Field(i))
		switch {
		case !bad:
			continue
		case f.Anonymous && f.Tag.Get("json") == "":
			return inner, true
		}

		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			name = f.Name
		}

		return join(name, inner), true
	}

	return "", false
}

// findInMap does not name the key: it can be the caller's data.
func findInMap(v reflect.Value) (field string, bad bool) {
	for it := v.MapRange(); it.Next(); {
		key := it.Key()
		if key.Kind() == reflect.String { // written as it is, whatever encoder it has
			key = reflect.ValueOf(key.String())
		}
		if _, bad := find(key); bad {
			return " (a key)", true
		}
		if inner, bad := find(it.Value()); bad {
			return join(" (a value)", inner), true
		}
	}

	return "", false
}

// join puts the name of a field before what was found inside it.
func join(name, inner string) string {
	if inner == "" || inner[0] == '[' || inner[0] == ' ' {
		return name + inner
	}

	return name + "." + inner
}

// encoded returns what the encoder that v has of its own writes.
func encoded(v reflect.Value) (text []byte, own bool) {
	if v.Kind() == reflect.Pointer && v.IsNil() || !v.CanInterface() {
		return nil, false
	}
	if v.Kind() != reflect.Pointer && v.CanAddr() {
		v = v.Addr() // encoding/json calls a method of the pointer too then
	}
	switch m := v.Interface().(type) {
	case json.Marshaler:
		text, _ = m.MarshalJSON()
	case encoding.TextMarshaler:
		text, _ = m.MarshalText()
	default:
		return nil, false
	}

	return text, true
}
