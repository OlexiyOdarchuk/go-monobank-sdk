package undoc

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// maxScan bounds the part of a body the shape writer reads. A longer
// body's shape is cut.
const maxScan = 256 << 10

// maxShapeDepth bounds the nesting a shape records; deeper values are
// cut.
const maxShapeDepth = 32

// shape is a body with every value replaced by its JSON type. An object
// keeps the keys that are JSON names of the model at that place, in the
// model's order, and merges every other key into one "?" after them. An
// array merges its elements into one. Values of several types at one
// place merge into a union of the types. A hidden field, one in
// sensitiveNames, is always shown as a string.
type shape struct {
	types  JSONType
	fields []*shapeField
	elem   *shape
}

type shapeField struct {
	name  string
	order int
	val   *shape
}

// field is the merged value of key name, at the given place in the
// order.
func (s *shape) field(name string, order int) *shape {
	for _, f := range s.fields {
		if f.name == name {
			return f.val
		}
	}
	f := &shapeField{name: name, order: order, val: &shape{}}
	i, _ := slices.BinarySearchFunc(s.fields, order, func(f *shapeField, o int) int { return f.order - o })
	s.fields = slices.Insert(s.fields, i, f)

	return f.val
}

// bodyShape reads the shape of body against the schema n. ok is false
// when body is not JSON. cut is true when the body was longer than the
// reader reads, or nested deeper than a shape records.
func bodyShape(body []byte, n *node) (s *shape, ok, cut bool) {
	part := body
	if len(part) > maxScan {
		part, cut = part[:maxScan], true
	} else if !json.Valid(part) {
		return nil, false, false
	}
	dec := json.NewDecoder(bytes.NewReader(part))
	dec.UseNumber()
	r := shapeReader{dec: dec}
	s = &shape{}
	if err := r.value(n, s, 0); err != nil && !cut {
		return nil, false, false
	}

	return s, true, cut || r.cut
}

type shapeReader struct {
	dec *json.Decoder
	cut bool
}

// value reads one value into s. n is the schema at this place, or nil
// where the model has none: every key there is "?".
func (r *shapeReader) value(n *node, s *shape, depth int) error {
	tok, err := r.dec.Token()
	if err != nil {
		return err
	}
	switch v := tok.(type) {
	case json.Delim:
		if depth >= maxShapeDepth {
			r.cut = true
			s.types |= delimType(v)

			return skipRest(r.dec)
		}
		if v == '{' {
			s.types |= Object

			return r.object(n, s, depth)
		}
		s.types |= Array
		var elem *node
		if n != nil && n.kind == listNode {
			elem = n.elem
		}
		if s.elem == nil {
			s.elem = &shape{}
		}
		for r.dec.More() {
			if err := r.value(elem, s.elem, depth+1); err != nil {
				return err
			}
		}
		_, err := r.dec.Token()

		return err
	default:
		s.types |= tokenType(tok)
	}

	return nil
}

func (r *shapeReader) object(n *node, s *shape, depth int) error {
	for r.dec.More() {
		tok, err := r.dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		name, order, child := unknownSeg, int(^uint(0)>>1), (*node)(nil)
		switch {
		case n != nil && n.kind == structNode:
			if i, ok := n.lookup(key); ok {
				name, order, child = n.fields[i].name, i, n.fields[i].node
			}
		case n != nil && n.kind == mapNode:
			child = n.elem
		}
		val := s.field(name, order)
		// By the key as it came: it may be one of a map, or unknown here.
		if sensitiveKey(key) {
			val.types |= String
			val = &shape{}
		}
		if err := r.value(child, val, depth+1); err != nil {
			return err
		}
	}
	_, err := r.dec.Token()

	return err
}

// skipRest reads past the rest of an object or array whose opening delimiter
// was read.
func skipRest(dec *json.Decoder) error {
	for open := 1; open > 0; {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '{' || d == '[' {
				open++
			} else {
				open--
			}
		}
	}

	return nil
}

// tokenType is the type of the value that tok is or opens, read with
// UseNumber.
func tokenType(tok json.Token) JSONType {
	switch v := tok.(type) {
	case json.Delim:
		return delimType(v)
	case string:
		return String
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			return Number
		}

		return Integer
	case bool:
		return Bool
	default:
		return Null
	}
}

func delimType(d json.Delim) JSONType {
	if d == '{' {
		return Object
	}

	return Array
}

// depth is how deep the shape nests.
func (s *shape) depth() int {
	if s == nil {
		return 0
	}
	d := 0
	for _, f := range s.fields {
		d = max(d, 1+f.val.depth())
	}
	if s.elem != nil {
		d = max(d, 1+s.elem.depth())
	}

	return d
}

// appendJSON writes the shape as JSON: a type string for a value of one
// scalar type or of several types, an object or an array for one of
// those types. Below maxDepth levels an object or an array is written
// as its type alone. A nil shape, or one the reader stopped in before
// it saw any type, is null. Members and elements without a type are
// left out: the reader stopped inside them.
func (s *shape) appendJSON(b []byte, maxDepth int) []byte {
	if s == nil || s.types == 0 {
		return append(b, "null"...)
	}
	switch {
	case s.types == Object && maxDepth > 0:
		b = append(b, '{')
		first := true
		for _, f := range s.fields {
			if f.val.types == 0 {
				continue
			}
			if !first {
				b = append(b, ',')
			}
			first = false
			b = strconv.AppendQuote(b, f.name)
			b = append(b, ':')
			b = f.val.appendJSON(b, maxDepth-1)
		}

		return append(b, '}')
	case s.types == Array && maxDepth > 0:
		b = append(b, '[')
		if s.elem != nil && s.elem.types != 0 {
			b = s.elem.appendJSON(b, maxDepth-1)
		}

		return append(b, ']')
	default:
		return strconv.AppendQuote(b, s.types.String())
	}
}
