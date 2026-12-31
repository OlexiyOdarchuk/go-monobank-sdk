package undoc

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Path is the path of a field: the SDK's JSON names joined by ".", with
// "[]" for an element of an array and "?" for a key the SDK does not
// know. It is built only from a model's schema, never from a body's
// keys.
type Path struct{ segs []string }

const (
	elemSeg    = "[]"
	unknownSeg = "?"
)

func (p Path) with(seg string) Path {
	segs := make([]string, len(p.segs), len(p.segs)+1)
	copy(segs, p.segs)

	return Path{append(segs, seg)}
}

// shown is p up to the first field of sensitiveNames, with the lists right
// after it: a hidden field is always shown as a string.
func (p Path) shown() Path {
	i := slices.IndexFunc(p.segs, sensitiveKey) + 1
	if i == 0 {
		return p
	}
	for i < len(p.segs) && p.segs[i] == elemSeg {
		i++
	}

	return Path{p.segs[:i]}
}

// String is the path as a report writes it, such as "accounts[].type";
// "" is the body itself.
func (p Path) String() string {
	var b strings.Builder
	for i, s := range p.segs {
		if i > 0 && s != elemSeg {
			b.WriteByte('.')
		}
		b.WriteString(s)
	}

	return b.String()
}

// Mismatch is the first field of a body that does not decode into the
// model, by its path, the JSON type the model expects there and the
// type that came. It holds no value from the body.
type Mismatch struct {
	path     Path
	expected JSONType
	got      JSONType
	enum     bool
	// inMap says the mismatch is inside a value of the map at path: the
	// path stops at the map, as its keys are data.
	inMap bool
	// hidden says it is at or inside a field of sensitiveNames, which the path
	// does not say when that is inside a map.
	hidden bool
}

// Path is where the mismatch is.
func (m Mismatch) Path() Path { return m.path }

// Text says what the mismatch is, for example
// "data.statementItem.amount: expected an integer, got a string". It is
// the text webhook.Unparsed.Reason has always had.
func (m Mismatch) Text() string {
	path := m.path.String()
	if path == "" {
		path = "body"
	}

	if m.inMap {
		path += ": a value in the map"
	}

	return path + ": expected " + m.expected.article() + ", got " + m.gotText()
}

// gotText names the type that came. For a number where an integer was
// expected it says why it does not fit, without its digits.
func (m Mismatch) gotText() string {
	if m.got != Integer && m.got != Number {
		return m.got.article()
	}
	switch {
	case m.expected != Integer:
		return "a number"
	case m.got == Number:
		return "a number with a fraction or an exponent"
	default:
		return "an integer out of range"
	}
}

// Mismatch finds the first field of raw, a valid JSON document, that
// does not decode into t: fields are visited in the order the model
// declares them, elements of an array in order. The types come from the
// model and from the first byte of each value, never from the decoder's
// error, which can quote a value. A field inside a map's value ends the
// path at the map, as the map's keys are data, and is marked as inside
// it. ok is false when raw decodes, and when raw is longer than the
// shape writer reads: the walk decodes each field again, so it is
// bounded the same way.
func (r *Registry) Mismatch(raw []byte, t reflect.Type) (m Mismatch, ok bool) {
	if len(raw) > maxScan {
		return Mismatch{}, false
	}

	return mismatch(raw, r.schema(t), Path{})
}

func mismatch(raw []byte, n *node, path Path) (Mismatch, bool) {
	if n.own && decodes(raw, n.typ) {
		return Mismatch{}, false // its decoder takes more than the names say
	}
	switch n.kind {
	case structNode:
		switch firstByte(raw) {
		case '{':
		case 'n':
			return Mismatch{}, false // null leaves the struct as it is
		default:
			return at(path, n, raw), true
		}
		subs := members(raw, n)
		for i, f := range n.fields {
			sub := subs[i]
			if sub == nil {
				continue
			}
			if m, ok := mismatch(sub, f.node, path.with(f.name)); ok {
				if sensitiveKey(f.name) {
					m = Mismatch{path: path.with(f.name), expected: f.node.jt, got: String, enum: f.node.enum, hidden: true}
				}

				return m, true
			}
		}

		return Mismatch{}, false
	case listNode:
		switch firstByte(raw) {
		case '[':
		case 'n':
			return Mismatch{}, false
		default:
			return at(path, n, raw), true
		}
		var found Mismatch
		hit := false
		each(raw, func(_ string, v json.RawMessage) bool {
			found, hit = mismatch(v, n.elem, path.with(elemSeg))

			return !hit
		})

		return found, hit
	case mapNode:
		switch firstByte(raw) {
		case '{':
		case 'n':
			return Mismatch{}, false
		default:
			return at(path, n, raw), true
		}
		var found Mismatch
		hit := false
		each(raw, func(key string, v json.RawMessage) bool {
			if m, ok := mismatch(v, n.elem, Path{}); ok {
				if sensitiveKey(key) {
					m = Mismatch{expected: n.elem.jt, got: String, enum: n.elem.enum, hidden: true}
				}
				found = Mismatch{path: path, expected: m.expected, got: m.got, enum: m.enum, hidden: m.hidden, inMap: true}
				hit = true
			}

			return !hit
		})

		return found, hit
	case opaqueNode:
		return Mismatch{}, false
	default:
		// The structs that hold these fields read null as unset, even where
		// the field's own type (epoch.Seconds) would refuse it.
		if firstByte(raw) == 'n' {
			return Mismatch{}, false
		}
		if n.quoted && decodesQuoted(raw, n.typ) || !n.quoted && decodes(raw, n.typ) {
			return Mismatch{}, false
		}

		return at(path, n, raw), true
	}
}

// mismatchAt is the mismatch at or inside the value at path, in which a
// position may stand in the brackets of a list. When all of the value
// decodes, it is the value itself that the SDK could not use. A hidden field is
// always shown as a string, so the path ends there. ok is false when there is
// no value at path.
func mismatchAt(raw []byte, n *node, path string) (m Mismatch, ok bool) {
	var p Path
	for seg := range strings.SplitSeq(path, ".") {
		name, rows, _ := strings.Cut(seg, "[")
		if name != "" {
			i, known := n.lookup(name)
			if !known {
				return Mismatch{}, false
			}
			raw, p, n = member(raw, n.fields[i].name), p.with(n.fields[i].name), n.fields[i].node
			if raw != nil && sensitiveKey(name) {
				return Mismatch{path: p, expected: n.jt, got: String, enum: n.enum, hidden: true}, true
			}
		}
		for rows != "" {
			at, rest, _ := strings.Cut(rows, "]")
			row, err := strconv.Atoi(at)
			if err != nil || n.kind != listNode || firstByte(raw) != '[' {
				return Mismatch{}, false
			}
			var elem json.RawMessage
			each(raw, func(_ string, v json.RawMessage) bool {
				if row == 0 {
					elem = v
				}
				row--

				return row >= 0
			})
			raw, p, n, rows = elem, p.with(elemSeg), n.elem, strings.TrimPrefix(rest, "[")
		}
		if raw == nil {
			return Mismatch{}, false
		}
	}
	if m, ok = mismatch(raw, n, p); !ok {
		m = at(p, n, raw)
	}

	return m, true
}

// withoutPositions is path with "[]" for each element of a list.
func withoutPositions(path string) string {
	var b strings.Builder
	in := false
	for _, c := range path {
		if in = c == '[' || in && c != ']'; !in || c == '[' {
			b.WriteRune(c)
		}
	}

	return b.String()
}

// decodesQuoted reports whether raw decodes into a field of type t with
// the ",string" option.
func decodesQuoted(raw []byte, t reflect.Type) bool {
	st := reflect.StructOf([]reflect.StructField{{Name: "V", Type: t, Tag: `json:"v,string"`}})
	obj := append(append([]byte(`{"v":`), raw...), '}')

	return json.Unmarshal(obj, reflect.New(st).Interface()) == nil
}

func at(path Path, n *node, raw []byte) Mismatch {
	return Mismatch{path: path, expected: n.jt, got: typeOf(raw), enum: n.enum}
}

func decodes(raw []byte, t reflect.Type) bool {
	return json.Unmarshal(raw, reflect.New(t).Interface()) == nil
}

// each calls f with each element of the array, or each key and value of the
// object, raw, in order, until f returns false.
func each(raw []byte, f func(key string, v json.RawMessage) bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return
	}
	object := firstByte(raw) == '{'
	for dec.More() {
		key := ""
		if object {
			tok, err := dec.Token()
			if err != nil {
				return
			}
			key, _ = tok.(string)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil || !f(key, v) {
			return
		}
	}
}

// typeOf is the JSON type of the valid JSON value raw. A number is an
// integer when it has neither a fraction nor an exponent.
func typeOf(raw []byte) JSONType {
	raw = bytes.TrimLeft(raw, " \t\r\n")
	switch firstByte(raw) {
	case '"':
		return String
	case '{':
		return Object
	case '[':
		return Array
	case 't', 'f':
		return Bool
	case 'n':
		return Null
	case 0:
		return 0
	}
	if bytes.ContainsAny(bytes.TrimRight(raw, " \t\r\n"), ".eE") {
		return Number
	}

	return Integer
}

// members are the values of the fields of n in the object obj, as [member]
// gives each.
func members(obj []byte, n *node) []json.RawMessage {
	subs := make([]json.RawMessage, len(n.fields))
	v := reflect.New(n.raw)
	if json.Unmarshal(obj, v.Interface()) != nil {
		return subs
	}
	for i := range subs {
		subs[i], _ = v.Elem().Field(i).Interface().(json.RawMessage)
	}

	return subs
}

// member is the value of key name in the object obj as the decoder would
// take it (a case-insensitive match, the last of repeated keys), or nil
// when there is none.
func member(obj []byte, name string) json.RawMessage {
	v := reflect.New(rawStruct(name))
	if json.Unmarshal(obj, v.Interface()) != nil {
		return nil
	}
	raw, _ := v.Elem().Field(0).Interface().(json.RawMessage)

	return raw
}

// rawStruct is a struct with a json.RawMessage for each name.
func rawStruct(names ...string) reflect.Type {
	fields := make([]reflect.StructField, len(names))
	for i, name := range names {
		fields[i] = reflect.StructField{
			Name: "V" + strconv.Itoa(i),
			Type: reflect.TypeFor[json.RawMessage](),
			Tag:  reflect.StructTag(`json:` + strconv.Quote(name)),
		}
	}

	return reflect.StructOf(fields)
}

func firstByte(raw []byte) byte {
	raw = bytes.TrimLeft(raw, " \t\r\n")
	if len(raw) == 0 {
		return 0
	}

	return raw[0]
}

// isEOF reports whether err ends a well-formed stream.
func isEOF(err error) bool { return errors.Is(err, io.EOF) }
