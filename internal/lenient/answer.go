package lenient

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

// maxDropped is how many dropped fields are kept.
const maxDropped = 256

// Left is a field that was left out.
type Left struct {
	// Path has the JSON names of the fields, with "[]" for an element.
	Path []string
	// Raw is the value that came.
	Raw json.RawMessage
}

// At is the path as text, such as "accounts[].id".
func (f Left) At() string { return at(f.Path) }

func at(path []string) string { return strings.ReplaceAll(strings.Join(path, "."), ".[]", "[]") }

// Answer decodes an answer of which the optional fields may come as another
// JSON type than the API documents. Such a field reads as absent, so it does
// not cost the caller the fields beside it, and is kept for a report of
// undocumented behaviour.
//
// The lenience is that of a call. It is not in the UnmarshalJSON of the
// models, because webhooks decode some of them and must refuse such an event.
type Answer struct {
	out     any
	strict  map[string]bool
	dropped []Left
	// all says that every field is strict.
	all bool
	row bool // it is a row of a list
}

// Into returns an Answer that decodes into out, a pointer. strict are the
// fields that the call needs, such as "accounts[].id", and lists that must not
// look empty: one that cannot be read is an error, as with encoding/json. In
// an optional field with such a field in it, the whole of the former is left
// out.
//
// A field of the model that is repeated is always an error, see [Repeated].
func Into(out any, strict ...string) *Answer {
	a := &Answer{out: out, strict: make(map[string]bool, len(strict))}
	for _, path := range strict {
		a.strict[path] = true
	}

	return a
}

// IntoRow is [Into] for a row of a list, see [RepeatedInRow].
func IntoRow(out any, strict ...string) *Answer {
	a := Into(out, strict...)
	a.row = true

	return a
}

// Strict returns an Answer that leaves nothing out, as encoding/json.
func Strict(out any) *Answer { return &Answer{out: out, all: true} }

// Model is what the answer was decoded into.
func (a *Answer) Model() any { return a.out }

// Dropped are the fields that were left out.
func (a *Answer) Dropped() []Left { return a.dropped }

// UnmarshalJSON decodes data as encoding/json does if everything fits, and
// only looks for what does not when something does not.
func (a *Answer) UnmarshalJSON(data []byte) error {
	a.dropped = nil
	out := reflect.ValueOf(a.out).Elem()
	if err := (repeats{row: a.row}).in(data, reflect.TypeOf(a.out)); err != nil {
		return explained{err}
	}
	fresh := reflect.New(out.Type())
	if a.all {
		if err := jsonfield.Unmarshal(data, fresh.Interface()); err != nil {
			return explained{err}
		}
	} else if err := json.Unmarshal(data, fresh.Interface()); err != nil {
		c := cleaner{strict: a.strict}
		data, _ = c.clean(data, out.Type(), nil, func(d json.RawMessage) bool { return decodes(d, out.Type()) })
		// A failed attempt may have filled a part of it.
		fresh = reflect.New(out.Type())
		if err := jsonfield.Unmarshal(data, fresh.Interface()); err != nil {
			return explained{err}
		}
		a.dropped = c.dropped
	}
	out.Set(fresh.Elem())

	return nil
}

// explained is an error of [jsonfield.Unmarshal], which package jsonfield need
// not look into again: it could not, because the type alone does not decode.
type explained struct{ error }

func (e explained) Unwrap() error { return e.error }
func (explained) Explained()      {}

type cleaner struct {
	strict  map[string]bool
	dropped []Left
}

// clean returns data, which fits says does not decode, without the optional
// parts that are the reason, and whether the rest decodes. t has the names of
// the fields. A member of an object is tried alone with the decoder of the
// whole object, which may read more than the type of the field says.
func (c *cleaner) clean(data json.RawMessage, t reflect.Type, path []string, fits func(json.RawMessage) bool) (json.RawMessage, bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var parts []json.RawMessage
	good := true
	part := func(value json.RawMessage, as reflect.Type, where []string, fits func(json.RawMessage) bool) (json.RawMessage, bool) {
		if fits(value) {
			return value, true
		}
		had := len(c.dropped)
		cleaned, ok := c.clean(value, as, where, fits)
		switch {
		case ok:
			return cleaned, true
		case c.strict[at(where)]:
			good = false

			return cleaned, true
		}
		// The whole of it goes, and what was dropped inside with it.
		if c.dropped = c.dropped[:had]; had < maxDropped {
			c.dropped = append(c.dropped, Left{append([]string(nil), where...), value})
		}

		return nil, false
	}
	switch {
	case startsWith(data, '{') && t.Kind() == reflect.Struct:
		each(data, func(key string, value json.RawMessage) {
			quoted, _ := json.Marshal(key)
			member := func(v json.RawMessage) json.RawMessage {
				return bytes.Join([][]byte{quoted, v}, []byte{':'})
			}
			if f, known := field(t, key); known {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				kept, ok := part(value, f.Type, append(path, name), func(v json.RawMessage) bool {
					return decodes(join('{', '}', member(v)), t)
				})
				if !ok {
					return
				}
				value = kept
			}
			parts = append(parts, member(value))
		})
		data = join('{', '}', parts...)
	case startsWith(data, '[') && t.Kind() == reflect.Slice:
		each(data, func(_ string, value json.RawMessage) {
			kept, ok := part(value, t.Elem(), append(path, "[]"), func(v json.RawMessage) bool { return decodes(v, t.Elem()) })
			if ok {
				parts = append(parts, kept)
			}
		})
		data = join('[', ']', parts...)
	default:
		return data, false
	}

	return data, good && fits(data)
}

func decodes(data json.RawMessage, t reflect.Type) bool {
	return json.Unmarshal(data, reflect.New(t).Interface()) == nil
}

func startsWith(data json.RawMessage, b byte) bool {
	data = bytes.TrimLeft(data, " \t\r\n")

	return len(data) > 0 && data[0] == b
}

func join(open, end byte, parts ...json.RawMessage) json.RawMessage {
	out := []byte{open}
	for i, p := range parts {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, p...)
	}

	return append(out, end)
}

// field is the field of the struct t that encoding/json reads the key into:
// of those with that name the shallowest.
func field(t reflect.Type, key string) (found reflect.StructField, ok bool) {
	for _, f := range fieldsOf(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && name != "-" && strings.EqualFold(name, key) && (!ok || len(f.Index) < len(found.Index)) {
			found, ok = f, true
		}
	}

	return found, ok
}

var visible sync.Map // of reflect.Type to []reflect.StructField

func fieldsOf(t reflect.Type) []reflect.StructField {
	if known, ok := visible.Load(t); ok {
		return known.([]reflect.StructField) //nolint:errcheck,forcetypeassert // only such are stored
	}
	fields := reflect.VisibleFields(t)
	visible.Store(t, fields)

	return fields
}

// each calls f for the members of an object or the elements of a list, in
// their order. data is valid JSON.
func each(data json.RawMessage, f func(key string, value json.RawMessage)) {
	dec := json.NewDecoder(bytes.NewReader(data))
	open, err := dec.Token()
	for err == nil && dec.More() {
		var key json.Token = ""
		if open == json.Delim('{') {
			if key, err = dec.Token(); err != nil {
				return
			}
		}
		var value json.RawMessage
		if err = dec.Decode(&value); err == nil {
			name, _ := key.(string)
			f(name, value)
		}
	}
}

// ClientInfo is the strict of a client-info answer: more, and what would hide
// an account, a jar or a client.
func ClientInfo(more ...string) []string {
	return append([]string{
		"accounts", "accounts[]", "accounts[].id", "jars", "jars[]", "jars[].id", "managedClients", "managedClients[]",
		"managedClients[].clientId", "managedClients[].accounts", "managedClients[].accounts[]", "managedClients[].accounts[].id",
	}, more...)
}
