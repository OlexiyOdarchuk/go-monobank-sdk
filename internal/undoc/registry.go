package undoc

import (
	"encoding"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// Registry describes the SDK's models where reflection alone cannot: the
// known values of string enums, the keys a type with its own
// UnmarshalJSON reads, and the JSON type of a single value such a type
// reads.
//
// A Registry is filled before use and only read afterwards; it is not
// safe to register while another goroutine reads. Reading from several
// goroutines is safe.
type Registry struct {
	enums map[reflect.Type]map[string]struct{}
	// sensitive are the enums whose unknown values no report describes.
	sensitive map[reflect.Type]struct{}
	wire      map[reflect.Type]reflect.Type
	leaves    map[reflect.Type]JSONType
	like      map[reflect.Type]reflect.Type
	unread    map[reflect.Type][]string

	// schemas caches each type's schema; a schema is never changed once
	// built. Registering clears it.
	mu      sync.Mutex
	schemas map[reflect.Type]*node
	// plans caches each type's enumPlan the same way.
	plans map[reflect.Type]*enumPlan
}

// NewRegistry is an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		enums:     map[reflect.Type]map[string]struct{}{},
		sensitive: map[reflect.Type]struct{}{},
		wire:      map[reflect.Type]reflect.Type{},
		leaves:    map[reflect.Type]JSONType{},
		like:      map[reflect.Type]reflect.Type{},
		unread:    map[reflect.Type][]string{},
	}
}

// changed drops the cached schemas and plans after a registration.
func (r *Registry) changed() {
	r.mu.Lock()
	r.schemas, r.plans = nil, nil
	r.mu.Unlock()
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
	r.changed()
}

// SensitiveEnum is [Enum] for a T that tells something about a person, such
// as a gender or a kind of identity document. A report says only that the
// value is unknown: not the value, its length or its character class.
//
// The report server takes such a report only for the fields in
// sensitiveNames (maintainer, 2026-12-30). One for a field of another name
// gives the warn and is not sent, until both lists have the name.
func SensitiveEnum[T ~string](r *Registry, values ...T) {
	r.sensitive[reflect.TypeFor[T]()] = struct{}{}
	Enum(r, values...)
}

// EnumHit is the value of the enum t at path, which [Registry.EnumKnown]
// does not know. got is the one JSON type the value came as: [String], or
// [Integer] when the model reads a number as text, with value then the
// number as it was written. Nothing of the value is kept, nor its type,
// when t is a [SensitiveEnum], or when the field has a name in
// sensitiveNames, marked or not.
// A hidden field is always shown as a string.
func (r *Registry) EnumHit(t reflect.Type, path Path, value string, got JSONType) EnumHit {
	path = path.shown()
	if r.withheld(t, path.String()) {
		return withheldHit(path)
	}

	return newEnumHit(path, value, got)
}

// withheld reports whether nothing may be said about a value of the enum t
// at path.
func (r *Registry) withheld(t reflect.Type, path string) bool {
	_, ok := r.sensitive[t]

	return ok || sensitivePath(path)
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
// copy of itself (type raw T) passes itself as wire, and one that reads a
// list or a map passes that. Without this, the keys under t are shown as
// "?".
//
// A field of wire whose type reads more than its own JSON type says so with
// a method ReadsAs, see [readsAs].
func (r *Registry) Keys(t, wire reflect.Type) {
	r.wire[t] = wire
	r.changed()
}

// ReadsLike registers that a value of type t is read by the decoder of the type
// as, wherever it is: a currency code that may also come as text. A report
// gives the type that as [readsAs].
func (r *Registry) ReadsLike(t, as reflect.Type) {
	r.like[t] = as
	r.changed()
}

// Leaf registers that t, which has its own UnmarshalJSON, reads a single
// value of JSON type jt, such as an integer for money.Money.
func (r *Registry) Leaf(t reflect.Type, jt JSONType) {
	r.leaves[t] = jt
	r.changed()
}

// Unread registers names that the spec has in the object t reads and the SDK
// leaves out on purpose, so that they are no [NewField]. A report still shows
// them as "?".
func (r *Registry) Unread(t reflect.Type, names ...string) {
	r.unread[t] = append(r.unread[t], names...)
	r.changed()
}

// readsAs is a type with its own UnmarshalJSON that stands for another one,
// such as an int that may also come as text, or a value that is dropped when
// it does not fit. A report gives the names and the expected type of the
// other; what the decoder takes is no mismatch.
type readsAs interface{ ReadsAs() reflect.Type }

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
	// typ is the Go type a leaf decodes into, and own that it has a decoder
	// of its own that the registry describes; then typ is set for any kind.
	typ reflect.Type
	own bool
	// quoted is a leaf with the ",string" option: its value comes as a
	// JSON string that holds it.
	quoted bool
	// fields are a struct's fields in declaration order, embedded
	// structs' fields in their place.
	fields []field
	byName map[string]int
	// unread are the lower-cased names that are no new fields, though the
	// model has no name of a report for them.
	unread map[string]struct{}
	// raw is a struct with the same names whose values are not decoded.
	raw reflect.Type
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
	if n == nil || n.kind != structNode || !ascii(key) {
		return 0, false
	}
	i, ok := n.byName[strings.ToLower(key)]

	return i, ok
}

// isUnread reports whether key is a name the SDK leaves out on purpose
// ([Registry.Unread]), or that of a field without a JSON name.
func (n *node) isUnread(key string) bool {
	_, ok := n.unread[strings.ToLower(key)]

	return ok && ascii(key)
}

func ascii(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}

	return true
}

// at is the field at path, as [Path.String] writes it, and its JSON type. It
// stops before a name the schema does not have, and at a hidden field, which is
// always shown as a string.
func (n *node) at(path string) (p Path, jt JSONType) {
	for seg := range strings.SplitSeq(path, ".") {
		name := strings.TrimRight(seg, elemSeg)
		if name != "" {
			i, ok := n.lookup(name)
			if !ok {
				break
			}
			p, n = p.with(n.fields[i].name), n.fields[i].node
			if sensitiveKey(name) {
				break
			}
		}
		for range strings.Count(seg, elemSeg) {
			if n.kind != listNode {
				break
			}
			p, n = p.with(elemSeg), n.elem
		}
	}

	return p, n.jt
}

var (
	jsonUnmarshaler = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// Has reports whether the type t has the field at path, in which "[]" is an
// element of a list.
func (r *Registry) Has(t reflect.Type, path []string) bool {
	if t == nil {
		return false
	}
	n := r.schema(t)
	for _, seg := range path {
		if n == nil {
			return false
		}
		if seg == elemSeg {
			if n.kind != listNode {
				return false
			}
			n = n.elem

			continue
		}
		i, ok := n.lookup(seg)
		if !ok {
			return false
		}
		n = n.fields[i].node
	}

	return true
}

// schema is the schema of t, built once and cached.
func (r *Registry) schema(t reflect.Type) *node {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n, ok := r.schemas[t]; ok {
		return n
	}
	n := r.build(t, map[reflect.Type]*node{})
	if r.schemas == nil {
		r.schemas = map[reflect.Type]*node{}
	}
	r.schemas[t] = n

	return n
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
	if as, ok := r.like[t]; ok {
		*n = *r.build(as, memo)

		return n
	}
	if jt, ok := r.leaves[t]; ok {
		n.jt = jt

		return n
	}
	if w, ok := r.wire[t]; ok {
		if n.own = true; w.Kind() == reflect.Struct {
			r.fillStruct(n, w, memo)
			n.leaveOut(r.unread[t])

			return n
		}
		*n = *r.build(w, memo)
		n.typ, n.own = t, true

		return n
	}
	pt := reflect.PointerTo(t)
	if as, ok := reflect.New(t).Interface().(readsAs); ok {
		*n = *r.build(as.ReadsAs(), memo)
		n.typ, n.own = t, true

		return n
	}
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
	fields := r.collect(w, memo)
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
	names := make([]string, len(n.fields))
	for i, f := range n.fields {
		names[i] = f.name
	}
	n.raw = rawStruct(names...)
	for _, c := range allCandidates(w) {
		if !c.tagged {
			n.leaveOut([]string{c.name})
		}
	}
	n.leaveOut(r.unread[w])
}

func (n *node) leaveOut(names []string) {
	for _, name := range names {
		if n.unread == nil {
			n.unread = map[string]struct{}{}
		}
		n.unread[strings.ToLower(name)] = struct{}{}
	}
}

// candidate is a field encoding/json may decode into, by its name.
type candidate struct {
	name   string
	tagged bool
	index  []int
	f      reflect.StructField
	quoted bool
}

// candidates are the fields of the struct t that encoding/json decodes
// into, by its rules: embedded structs without a tag are promoted, a
// shallower field hides a deeper one of the same name, and of several
// at one depth the single tagged one wins, else none. A winner without
// a json tag is left out, so its key shows as "?": the allowlist is
// the models' tags. The fields are in encoding/json's order.
func candidates(t reflect.Type) []candidate {
	return slices.DeleteFunc(allCandidates(t), func(c candidate) bool { return !c.tagged })
}

// allCandidates are the [candidates] with those that have no JSON name.
func allCandidates(t reflect.Type) []candidate {
	type level struct {
		typ   reflect.Type
		index []int
	}
	var all []candidate
	seen := map[reflect.Type]bool{}
	for next := []level{{typ: t}}; len(next) > 0; {
		current := next
		next = nil
		depthNames := map[string][]candidate{}
		var order []string
		for _, l := range current {
			if seen[l.typ] {
				continue
			}
			seen[l.typ] = true
			for i := range l.typ.NumField() {
				f := l.typ.Field(i)
				ft := f.Type
				if ft.Name() == "" && ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if f.Anonymous {
					if !f.IsExported() && ft.Kind() != reflect.Struct {
						continue
					}
				} else if !f.IsExported() {
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, opts, _ := strings.Cut(tag, ",")
				index := append(append([]int{}, l.index...), i)
				if name == "" && f.Anonymous && ft.Kind() == reflect.Struct {
					next = append(next, level{typ: ft, index: index})

					continue
				}
				c := candidate{name: name, tagged: name != "", index: index, f: f}
				if !c.tagged {
					c.name = f.Name
				}
				c.quoted = hasOption(opts, "string") && quotable(ft)
				if _, ok := depthNames[c.name]; !ok {
					order = append(order, c.name)
				}
				depthNames[c.name] = append(depthNames[c.name], c)
			}
		}
		for _, name := range order {
			cs := depthNames[name]
			if hidden(all, name) {
				continue
			}
			var win []candidate
			for _, c := range cs {
				if c.tagged {
					win = append(win, c)
				}
			}
			switch {
			case len(cs) == 1:
				all = append(all, cs[0])
			case len(win) == 1:
				all = append(all, win[0])
			default:
				// Ambiguous: encoding/json decodes none of them. Keep the
				// name taken so a deeper field does not show it either.
				all = append(all, candidate{name: name})
			}
		}
	}
	slices.SortFunc(all, func(a, b candidate) int { return slices.Compare(a.index, b.index) })

	return all
}

// collect is the schema of each of the [candidates] of t.
func (r *Registry) collect(t reflect.Type, memo map[reflect.Type]*node) []field {
	all := candidates(t)
	out := make([]field, 0, len(all))
	for _, c := range all {
		n := r.build(c.f.Type, memo)
		if c.quoted {
			n = &node{kind: leafNode, jt: String, typ: n.typ, quoted: true}
		}
		out = append(out, field{name: c.name, node: n})
	}

	return out
}

// hidden reports whether a shallower field already took name.
func hidden(all []candidate, name string) bool {
	return slices.ContainsFunc(all, func(c candidate) bool { return c.name == name })
}

func hasOption(opts, opt string) bool {
	for o := range strings.SplitSeq(opts, ",") {
		if o == opt {
			return true
		}
	}

	return false
}

// quotable reports whether the ",string" option applies to a field of
// type t: encoding/json honours it for strings, numbers and booleans.
func quotable(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.String, reflect.Float32, reflect.Float64,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return true
	default:
		return false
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
