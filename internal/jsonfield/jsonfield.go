// Package jsonfield decodes JSON with errors that name the field that could
// not be read and never its value: the bank's answers and callbacks hold
// personal data, and error text ends up in logs.
package jsonfield

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
//
// An error with a method Explained is left as it is: the type of the whole of
// data used this package itself.
func Explain(err error, data []byte, t reflect.Type) error {
	if _, ok := err.(interface{ Explained() }); ok { //nolint:errorlint // of the outermost type only
		return err
	}
	if _, ok := errors.AsType[*json.SyntaxError](err); ok {
		return NotJSON(err)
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
		_, large := errors.AsType[*somewhereIn](cause)
		switch {
		case large && path != "":
			return &decodeError{msg: fmt.Sprintf("a value inside field %q has another type", path), err: &clean}
		case large:
			return &decodeError{msg: "a value has another type", err: &clean}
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

// NotJSON returns err, of a [json.Decoder], with a text of this package if data
// was not JSON, and as it is otherwise. The text of encoding/json quotes a
// character of the data.
func NotJSON(err error) error {
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return &decodeError{msg: fmt.Sprintf("not JSON (offset %d)", se.Offset), err: se}
	}

	return err
}

// Whole reports whether data, of which the end was cut off, is a whole object,
// list or string. A number could have lost digits, and true, false and null
// are not what the bank answers a request that changes something with.
func Whole(data []byte) bool {
	data = bytes.TrimSpace(data)

	return len(data) > 0 && strings.IndexByte(`{["`, data[0]) >= 0 && json.Valid(data)
}

// TextBefore returns the string name of the JSON object that data starts with,
// "" if there is none before the first place that cannot be read: the end of a
// broken answer, or text after the object. The last one counts, in any letter
// case, as encoding/json reads it.
func TextBefore(data []byte, name string) (text string) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return text
		}
		var value any
		if dec.Decode(&value) != nil {
			return text
		}
		if key, _ := key.(string); strings.EqualFold(key, name) {
			text, _ = value.(string)
		}
	}

	return text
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

// maxMasked is the longest value that [maskOf] looks through.
const maxMasked = 64 << 10

// maskOf returns a function that hides every text and number of value in the
// text of an error, on its own or in quotes. For a long value it hides the
// whole text.
func maskOf(value []byte) func(string) string {
	if len(value) > maxMasked {
		return func(string) string { return redact.Mask }
	}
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
			// Most rows are fine, and one decoding is cheaper than a look inside.
			if json.Unmarshal(item, reflect.New(t.Elem()).Interface()) == nil {
				continue
			}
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
	p := prober{refused: err, bytes: maxProbed}
	path, data = p.probe(data, frame{}, decode)
	if p.spent() {
		return path, data, &somewhereIn{p.refused}
	}

	return path, data, p.refused
}

// somewhereIn is the error of a value that was too large to find the part of it
// that is wrong.
type somewhereIn struct{ error }

func (e *somewhereIn) Unwrap() error { return e.error }

// maxProbed is how many bytes [prober] reads and decodes in all: the name of a
// field is not worth more than some tens of milliseconds.
const maxProbed = 2 << 20

// prober finds the part of a value that decoding refuses with the error
// refused, by its text. It is for a type that decodes itself, whose fields
// cannot be read from the type: what encoding/json says of the field in it
// depends on the Go version. When bytes runs out, it stops at what it has found.
type prober struct {
	refused error
	bytes   int // left to spend
}

// frame is the JSON around a part.
type frame struct{ before, after []byte }

// refuses reports whether decode gives the error looked for when part stands
// in f.
func (p *prober) refuses(decode func(json.RawMessage) error, f frame, part []byte) bool {
	size := len(f.before) + len(part) + len(f.after)
	if !p.spend(size) {
		return false
	}
	err := decode(slices.Concat(f.before, part, f.after))

	return err != nil && err.Error() == p.refused.Error()
}

// spend takes n from the bytes left; false says that there is no more to spend.
func (p *prober) spend(n int) bool {
	p.bytes -= n

	return !p.spent()
}

func (p *prober) spent() bool { return p.bytes <= 0 }

// probe returns the path of the guilty part of data, which stands in f, and
// its JSON, or no path and data when no part can be told.
func (p *prober) probe(data json.RawMessage, f frame, decode func(json.RawMessage) error) (path string, value json.RawMessage) {
	if !p.spend(len(data)) {
		return "", data
	}
	whole := split(data)
	for _, keep := range []bool{false, true} {
		if i, inner := p.guilty(whole, f, keep, decode); i >= 0 {
			path, value = p.probe(whole.parts[i].value, inner, decode)

			return joinPath(whole.parts[i].name, path), value
		}
	}

	return "", data
}

// guilty finds by halves the first part that makes decode give the error, and
// returns its place and the frame of its value; the place is -1 if there is no
// such part.
//
// Only the parts that are looked at have their values, so all the probes
// together cost about as much as two of the whole. With keep those before them
// stay, for a type that does not bear it. The part found has to be the one:
// with null in its place the error is gone.
func (p *prober) guilty(whole container, f frame, keep bool, decode func(json.RawMessage) error) (int, frame) {
	lo, hi := 0, len(whole.parts)
	if hi == 0 {
		return -1, frame{}
	}
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if p.refuses(decode, whole.around(f, lo, keep), whole.join(lo, mid)) {
			hi = mid
		} else {
			lo = mid
		}
	}
	inner := whole.around(f, lo, keep)
	inner.before = append(inner.before, whole.parts[lo].key...)
	if !p.refuses(decode, inner, whole.parts[lo].value) || p.refuses(decode, inner, []byte("null")) || p.spent() {
		return -1, frame{}
	}

	return lo, inner
}

// container is a JSON object or list in parts; it has none for other JSON.
type container struct {
	open, end string
	parts     []part
}

// part is an item of a list, or a member of an object with its key and colon.
type part struct {
	name  string
	key   []byte
	value json.RawMessage
}

func split(data json.RawMessage) container {
	dec := json.NewDecoder(bytes.NewReader(data))
	var whole container
	switch first, _ := dec.Token(); first {
	case json.Delim('{'):
		whole.open, whole.end = "{", "}"
	case json.Delim('['):
		whole.open, whole.end = "[", "]"
	default:
		return whole
	}
	for dec.More() {
		next := part{name: "[" + strconv.Itoa(len(whole.parts)) + "]"}
		if whole.open == "{" {
			key, _ := dec.Token()
			next.name, _ = key.(string)
			quoted, _ := json.Marshal(next.name)
			next.key = append(quoted, ':')
		}
		if dec.Decode(&next.value) != nil {
			return container{} // cannot be: data was decoded before
		}
		whole.parts = append(whole.parts, next)
	}

	return whole
}

func (c container) join(lo, hi int) []byte {
	var b []byte
	for i, part := range c.parts[lo:hi] {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(append(b, part.key...), part.value...)
	}

	return b
}

// around returns the frame, itself in f, of parts that begin with lo. Those
// after them are left out, and those before are blank: a member is left out
// too, and an item is null, because Go 1.27 has the index in the text. With
// keep those before lo stay.
func (c container) around(f frame, lo int, keep bool) frame {
	before := append(slices.Clone(f.before), c.open...)
	switch {
	case keep && lo > 0:
		before = append(append(before, c.join(0, lo)...), ',')
	case c.open == "[":
		before = append(before, strings.Repeat("null,", lo)...)
	}

	return frame{before, slices.Concat([]byte(c.end), f.after)}
}

func joinPath(first, rest string) string {
	if rest == "" || rest[0] == '[' {
		return first + rest
	}

	return first + "." + rest
}
