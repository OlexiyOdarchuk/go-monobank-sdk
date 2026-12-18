package undoc

import (
	"encoding"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// Registry describes the SDK's models where reflection alone cannot: the
// known values of string enums, the keys a type with its own
// UnmarshalJSON reads, and the JSON type of a single value such a type
// reads.
//
// A Registry is filled before use and only read afterwards; it is not
// safe to register while another goroutine reads.
type Registry struct {
	enums  map[reflect.Type]map[string]struct{}
	wire   map[reflect.Type]reflect.Type
	leaves map[reflect.Type]JSONType
}

// NewRegistry is an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		enums:  map[reflect.Type]map[string]struct{}{},
		wire:   map[reflect.Type]reflect.Type{},
		leaves: map[reflect.Type]JSONType{},
	}
}

// Enum registers the known values of the string enum T. A value of T
// outside them is an [UnknownValue].
func Enum[T ~string](r *Registry, values ...T) {
	t := reflect.TypeFor[T]()
	set := r.enums[t]
	if set == nil {
		set = make(map[string]struct{}, len(values))
		r.enums[t] = set
	}
	for _, v := range values {
		set[string(v)] = struct{}{}
	}
}

// EnumTypes lists the registered enum types.
func (r *Registry) EnumTypes() []reflect.Type {
	out := make([]reflect.Type, 0, len(r.enums))
	for t := range r.enums {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b reflect.Type) int { return strings.Compare(a.String(), b.String()) })

	return out
}

// EnumKnown reports whether t is a registered enum, and whether v is one
// of its values.
func (r *Registry) EnumKnown(t reflect.Type, v string) (registered, known bool) {
	set, registered := r.enums[t]
	_, known = set[v]

	return registered, known
}

// Keys registers that t, which has its own UnmarshalJSON, reads the keys
// of the struct wire, by wire's JSON tags. A type that decodes through a
// copy of itself (type raw T) passes itself as wire. Without this, the
// keys under t are shown as "?".
func (r *Registry) Keys(t, wire reflect.Type) { r.wire[t] = wire }

// Leaf registers that t, which has its own UnmarshalJSON, reads a single
// value of JSON type jt, such as an integer for money.Money.
func (r *Registry) Leaf(t reflect.Type, jt JSONType) { r.leaves[t] = jt }

// nodeKind says how a model type reads JSON.
type nodeKind uint8

const (
	// leafNode reads one value; jt is its JSON type, or 0 when the SDK
	// cannot tell (a type with its own UnmarshalJSON, not registered).
	leafNode nodeKind = iota
	// structNode reads an object by the names of its fields.
	structNode
	// mapNode reads an object whose keys are data.
	mapNode
	// listNode reads an array.
	listNode
	// opaqueNode reads anything (any, json.RawMessage).
	opaqueNode
)

// node is the schema of a model type: which keys are names of the SDK,
// and what JSON type each value has.
type node struct {
	kind nodeKind
	jt   JSONType
	// enum is the type when it is a registered enum.
	enum bool
	// typ is the Go type a leaf decodes into.
	typ reflect.Type
	// fields are a struct's fields in declaration order, embedded
	// structs' fields in their place.
	fields []field
	byName map[string]int
	// elem is the value of a map or the element of a list.
	elem *node
}

type field struct {
	name string
	node *node
}

// lookup is the index of the field whose name matches key the way
// encoding/json matches it, compared under ASCII case folding only: a
// key with other letters is never shown, even if a Unicode folding would
// match.
func (n *node) lookup(key string) (int, bool) {
	if n == nil || n.kind != structNode {
		return 0, false
	}
	for i := range len(key) {
		if key[i] >= utf8.RuneSelf {
			return 0, false
		}
	}
	i, ok := n.byName[strings.ToLower(key)]

	return i, ok
}

var (
	jsonUnmarshaler = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// schema is the schema of t. It is built anew on each call; callers
// keep it.
func (r *Registry) schema(t reflect.Type) *node {
	return r.build(t, map[reflect.Type]*node{})
}

func (r *Registry) build(t reflect.Type, memo map[reflect.Type]*node) *node {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if n, ok := memo[t]; ok {
		return n
	}
	n := &node{kind: leafNode, typ: t}
	memo[t] = n
	if jt, ok := r.leaves[t]; ok {
		n.jt = jt

		return n
	}
	if w, ok := r.wire[t]; ok {
		r.fillStruct(n, w, memo)

		return n
	}
	pt := reflect.PointerTo(t)
	switch {
	case pt.Implements(jsonUnmarshaler) || t.Implements(jsonUnmarshaler):
		if t == reflect.TypeFor[json.RawMessage]() {
			n.kind = opaqueNode
		}
		// Its own decoder: the SDK cannot tell what it reads.
		return n
	case pt.Implements(textUnmarshaler) || t.Implements(textUnmarshaler):
		n.jt = String

		return n
	}
	switch t.Kind() {
	case reflect.Interface:
		n.kind = opaqueNode
	case reflect.Struct:
		r.fillStruct(n, t, memo)
	case reflect.Map:
		n.kind, n.jt = mapNode, Object
		n.elem = r.build(t.Elem(), memo)
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			n.jt = String // base64

			break
		}
		n.kind, n.jt = listNode, Array
		n.elem = r.build(t.Elem(), memo)
	case reflect.String:
		n.jt = String
		_, n.enum = r.enums[t]
	case reflect.Bool:
		n.jt = Bool
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n.jt = Integer
	case reflect.Float32, reflect.Float64:
		n.jt = Number
	default:
		// Channels and functions do not decode.
	}

	return n
}

// fillStruct makes n the schema of the struct w. A struct without JSON
// names stays a leaf of unknown type: it is a single value on the wire
// with its own decoder.
func (r *Registry) fillStruct(n *node, w reflect.Type, memo map[reflect.Type]*node) {
	var fields []field
	r.collect(w, memo, &fields, map[reflect.Type]bool{})
	if len(fields) == 0 {
		return
	}
	n.kind, n.jt = structNode, Object
	n.byName = make(map[string]int, len(fields))
	for _, f := range fields {
		k := strings.ToLower(f.name)
		if _, dup := n.byName[k]; dup {
			continue
		}
		n.byName[k] = len(n.fields)
		n.fields = append(n.fields, f)
	}
}

// collect appends the fields of the struct t that have a JSON name, and
// those of embedded structs without a tag, which encoding/json promotes.
// A field without a json tag is left out: the allowlist is the models'
// tags.
func (r *Registry) collect(t reflect.Type, memo map[reflect.Type]*node, out *[]field, seen map[reflect.Type]bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		tag, tagged := f.Tag.Lookup("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" && !strings.Contains(tag, ",") {
			continue
		}
		if f.Anonymous && name == "" {
			et := f.Type
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct {
				r.collect(et, memo, out, seen)

				continue
			}
		}
		if !tagged || name == "" || !f.IsExported() {
			continue
		}
		*out = append(*out, field{name: name, node: r.build(f.Type, memo)})
	}
}

// Names is the set of JSON names in models and the types under them.
type Names struct {
	// m holds them lower-cased, exact as the models spell them.
	m, exact map[string]struct{}
}

// Names collects the JSON names of t and every type it reaches.
func (r *Registry) Names(t reflect.Type) Names { return r.NamesOf(t) }

// NamesOf collects the JSON names of every given type and the types
// they reach: the SDK's own list, for [Vocab].
func (r *Registry) NamesOf(types ...reflect.Type) Names {
	set, exact := map[string]struct{}{}, map[string]struct{}{}
	var walk func(n *node)
	seen := map[*node]bool{}
	walk = func(n *node) {
		if n == nil || seen[n] {
			return
		}
		seen[n] = true
		for _, f := range n.fields {
			set[strings.ToLower(f.name)] = struct{}{}
			exact[f.name] = struct{}{}
			walk(f.node)
		}
		walk(n.elem)
	}
	for _, t := range types {
		walk(r.schema(t))
	}

	return Names{m: set, exact: exact}
}

// hasExact reports whether k is one of the names, spelled as the model
// spells it.
func (n Names) hasExact(k string) bool {
	_, ok := n.exact[k]

	return ok
}

// Has reports whether k is one of the names, compared under ASCII case
// folding as the decoder matches keys.
func (n Names) Has(k string) bool {
	for i := range len(k) {
		if k[i] >= utf8.RuneSelf {
			return false
		}
	}
	_, ok := n.m[strings.ToLower(k)]

	return ok
}

// List is the names, sorted.
func (n Names) List() []string {
	out := make([]string, 0, len(n.m))
	for k := range n.m {
		out = append(out, k)
	}
	slices.Sort(out)

	return out
}
