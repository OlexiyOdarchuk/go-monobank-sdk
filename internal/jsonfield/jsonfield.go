// Package jsonfield decodes JSON with errors that name the field that could
// not be read and never its value: the bank's answers and callbacks hold
// personal data, and error text ends up in logs.
package jsonfield

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// decodeError is the error of an answer, with a text of this package.
type decodeError struct {
	msg string
	err error
}

func (e *decodeError) Error() string { return e.msg }
func (e *decodeError) Unwrap() error { return e.err }

// UnusableAnswer marks the error of an answer that came and cannot be used.
// laravelmonobank, another module, looks for the method with errors.As.
func (e *decodeError) UnusableAnswer() {}

// Unusable returns err with the mark of an answer that cannot be used.
func Unusable(err error) error { return &decodeError{msg: err.Error(), err: err} }

// Explain returns err, which decoding data into a value of type t gave, with
// the path of the field and without the value, at every level of its chain.
// A [*json.UnmarshalTypeError], a [*json.SyntaxError] and a
// [*time.ParseError] can still be found with errors.As, the first and the
// last without the value; so can the error of a type that decodes itself, if
// its own text does not repeat the value.
//
// An error with a method Explained is left as it is: the type of the whole of
// data used this package itself.
//
// The path has the names of t only: where the data has another key, inside of a
// type that decodes itself, the path ends before it.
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
	path, inside, value, cause := unreadable(data, t)
	if cause == nil { // in a repeated key, of which unreadable sees one value
		return &decodeError{msg: "a field has a value of another type", err: withoutValue(err)}
	}
	te, ok := errors.AsType[*json.UnmarshalTypeError](cause)
	if ok {
		clean := *withoutValue(te).(*json.UnmarshalTypeError) //nolint:errorlint,forcetypeassert // the type is kept
		clean.Field = listIndex.ReplaceAllString(path, "")    // as encoding/json writes it
		_, large := errors.AsType[*somewhereIn](cause)
		inside = inside || large
		switch {
		case inside && path != "":
			return &decodeError{msg: fmt.Sprintf("a value inside field %q has another type", path), err: &clean}
		case inside:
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
	switch {
	case inside && path != "":
		name = fmt.Sprintf("a value inside field %q", path)
	case inside:
		name = "a value"
	case path != "":
		name = fmt.Sprintf("field %q", path)
	}
	if pe, ok := errors.AsType[*time.ParseError](cause); ok {
		return &decodeError{msg: name + " is not a date", err: withoutValue(pe)}
	}
	if namesField(cause) && path == "" {
		return Unusable(cause)
	}
	cause = redact.Error(cause, maskOf(value))
	if path == "" {
		return Unusable(cause)
	}

	return &decodeError{msg: name + ": " + cause.Error(), err: cause}
}

// NotJSON returns err, of a [json.Decoder], with a text of this package if data
// was not JSON: the text of encoding/json quotes a character of the data. An
// end in the middle of the JSON keeps its text, and any other error, of the
// reader, is returned as it is.
func NotJSON(err error) error {
	if se, ok := errors.AsType[*json.SyntaxError](err); ok {
		return &decodeError{msg: fmt.Sprintf("not JSON (offset %d)", se.Offset), err: se}
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return Unusable(err)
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
// broken answer, or text after the object. The name counts in any letter case,
// as encoding/json reads it. One that came twice before that place is "" too:
// which of the two the bank means is not known.
func TextBefore(data []byte, name string) (text string) {
	came := false
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return text
		}
		key, _ := token.(string)
		named := strings.EqualFold(key, name)
		if named && came {
			return ""
		}
		var value any
		if dec.Decode(&value) != nil {
			return text
		}
		if named {
			came = true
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
// the JSON that the error may quote and the error it gives. The path is empty
// for data itself; inside says that the part is somewhere inside of what the
// path names. The error is nil when everything decodes.
func unreadable(data json.RawMessage, t reflect.Type) (path string, inside bool, value json.RawMessage, err error) {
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
			if path, inside, value, err = unreadable(item, t.Elem()); err != nil {
				return joinPath("["+strconv.Itoa(i)+"]", path), inside, value, err
			}
		}

		return "", false, nil, nil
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
				if path, inside, value, err = unreadable(withoutFieldsOf(t, data, fields), f.Type); err != nil {
					return path, inside, value, err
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
				if path, inside, value, err = unreadable(v, f.Type); err != nil {
					return joinPath(name, path), inside, value, err
				}
			}
		}

		return "", false, nil, nil
	}
	decode := func(data json.RawMessage) error { return json.Unmarshal(data, reflect.New(t).Interface()) }
	err = decode(data)
	if err == nil || !leaf {
		return "", false, data, err
	}
	if namesField(err) {
		return "", false, data, err
	}
	p := prober{refused: err, bytes: maxProbed}
	path, inside = named(p.probe(data, frame{}, decode), t)
	if p.spent() {
		return path, inside, data, &somewhereIn{p.refused}
	}

	// The error is about a part, but the type saw all of data and may quote it.
	return path, inside, data, p.refused
}

// named returns the path of the parts, which [prober] read in the data, as far
// as t knows them: a key that t has no field for could be anything. more says
// that the path goes on. Of a field without a tag the key is taken, which
// differs in its case only.
func named(parts []part, t reflect.Type) (path string, more bool) {
	for _, next := range parts {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if next.key == nil {
			path += next.name
			t = rowOf(t)

			continue
		}
		name, of := fieldOf(t, next.name)
		if of == nil {
			return path, true
		}
		path, t = joinPath(path, name), of
	}

	return path, false
}

// rowOf returns the type of the rows of t, a list or a struct that holds
// nothing but one; of another type nothing is known.
func rowOf(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Struct && t.NumField() == 1 {
		t = t.Field(0).Type
	}
	if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		return t.Elem()
	}

	return reflect.TypeFor[any]()
}

// fieldOf returns the name and the type of the field of t, or of a struct
// embedded in it, that encoding/json fills from key; the type is nil if there
// is none.
func fieldOf(t reflect.Type, key string) (string, reflect.Type) {
	if t.Kind() != reflect.Struct {
		return "", nil
	}
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case !f.IsExported() || name == "-" || name == "" && f.Anonymous:
		case name == "" && strings.EqualFold(f.Name, key):
			return key, f.Type
		case name != "" && strings.EqualFold(name, key):
			return name, f.Type
		}
	}

	return "", nil
}

// withoutFieldsOf returns data, whose members are fields, without those that t
// has a field of its own for: it takes them before a struct embedded in it.
func withoutFieldsOf(t reflect.Type, data json.RawMessage, fields map[string]json.RawMessage) json.RawMessage {
	rest := maps.Clone(fields)
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" && !f.Anonymous {
			name = f.Name
		}
		if f.IsExported() && name != "" {
			maps.DeleteFunc(rest, func(key string, _ json.RawMessage) bool { return strings.EqualFold(key, name) })
		}
	}
	if len(rest) == len(fields) {
		return data
	}
	left, _ := json.Marshal(rest) // read from JSON before

	return left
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

// probe returns the parts that lead to the guilty one in data, which stands in
// f, each inside of the one before it. There are none when it cannot be told.
func (p *prober) probe(data json.RawMessage, f frame, decode func(json.RawMessage) error) []part {
	if !p.spend(len(data)) {
		return nil
	}
	whole := split(data)
	for _, keep := range []bool{false, true} {
		if i, inner := p.guilty(whole, f, keep, decode); i >= 0 {
			return append([]part{whole.parts[i]}, p.probe(whole.parts[i].value, inner, decode)...)
		}
	}

	return nil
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
	name  string // the key, or the place in the list: "[2]"
	key   []byte // nil in a list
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
	if first == "" || rest == "" || rest[0] == '[' {
		return first + rest
	}

	return first + "." + rest
}
