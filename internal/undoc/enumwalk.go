package undoc

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// enumPlan is the way to the registered enums in a value of a model type. A
// type without any has no plan, so an answer without enums costs one lookup.
type enumPlan struct {
	// enum is the type of an enum, and known its values; nil for others.
	enum  reflect.Type
	known map[string]struct{}
	// elem is the plan of a list's elements.
	elem *enumPlan
	// fields are the fields of a struct that lead to an enum.
	fields []planField
}

type planField struct {
	index []int
	name  string
	plan  *enumPlan
}

// plan is the plan of t, built once and cached; nil when t has no enums.
func (r *Registry) plan(t reflect.Type) *enumPlan {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.plans[t]; ok {
		return p
	}
	p := r.buildPlan(t, map[reflect.Type]*enumPlan{})
	if r.plans == nil {
		r.plans = map[reflect.Type]*enumPlan{}
	}
	r.plans[t] = p

	return p
}

// buildPlan follows the JSON tags of t itself, also when t has a decoder of
// its own: the walk reads the decoded value. Maps are left out, since a path
// ends at them, and so are fields without a tag, which have no name in a
// report.
func (r *Registry) buildPlan(t reflect.Type, memo map[reflect.Type]*enumPlan) *enumPlan {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if p, ok := memo[t]; ok {
		return p
	}
	p := &enumPlan{}
	memo[t] = p // a type inside itself gets this plan before it is filled
	if known, ok := r.enums[t]; ok {
		p.enum, p.known = t, known

		return p
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		p.elem = r.buildPlan(t.Elem(), memo)
	case reflect.Struct:
		for _, c := range candidates(t) {
			if sub := r.buildPlan(c.f.Type, memo); sub != nil {
				p.fields = append(p.fields, planField{index: c.index, name: c.name, plan: sub})
			}
		}
	default:
	}
	if p.elem == nil && p.fields == nil {
		memo[t] = nil

		return nil
	}

	return p
}

// walk calls f for each value in v that its enum does not know, until f
// returns false. An empty value is not one: it is also what an absent field
// decodes to. path is good only during the call.
func (p *enumPlan) walk(v reflect.Value, path []string, f func(enum reflect.Type, path []string, value string) bool) bool {
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if p == nil || !v.IsValid() {
		return true
	}
	switch {
	case p.enum != nil:
		s := v.String()
		if _, ok := p.known[s]; ok || strings.TrimSpace(s) == "" {
			return true
		}

		return f(p.enum, path, s)
	case p.elem != nil:
		path = append(path, elemSeg)
		for i := range v.Len() {
			if !p.elem.walk(v.Index(i), path, f) {
				return false
			}
		}
	default:
		for _, fl := range p.fields {
			var sub reflect.Value // stays invalid behind a nil embedded struct
			if len(fl.index) == 1 {
				sub = v.Field(fl.index[0])
			} else {
				sub, _ = v.FieldByIndexErr(fl.index)
			}
			if !fl.plan.walk(sub, append(path, fl.name), f) {
				return false
			}
		}
	}

	return true
}

// typeAt is the JSON type value came as at path in raw. It is a string
// unless raw has the value there as something else, which only a decoder of
// the model's own reads as text. A body longer than a report reads is not
// searched.
func typeAt(raw []byte, path []string, value string) JSONType {
	if len(raw) > maxScan {
		return String
	}
	if jt := findType(raw, path, value); jt != 0 {
		return jt
	}

	return String
}

// findType looks through every element of the lists on the way: a client may
// have left rows out, so their positions say nothing.
func findType(raw []byte, path []string, value string) (jt JSONType) {
	if len(path) == 0 {
		if textOf(raw) == value {
			return typeOf(raw)
		}

		return 0
	}
	if path[0] != elemSeg {
		return findType(member(raw, path[0]), path[1:], value)
	}
	if firstByte(raw) != '[' {
		return 0
	}
	each(raw, func(_ string, v json.RawMessage) bool {
		jt = findType(v, path[1:], value)

		return jt == 0
	})

	return jt
}

// textOf is a JSON string's text, and any other value as it is written.
func textOf(raw []byte) string {
	if firstByte(raw) != '"' {
		return strings.TrimSpace(string(raw))
	}
	var s string
	_ = json.Unmarshal(raw, &s)

	return s
}

// Undescribed lists what the registry does not say about the models types,
// for a test of the package they are in: each field with a string type of its
// own that is not a registered enum, and each with a decoder of its own that
// neither [Registry.Keys] nor [Registry.Leaf] describes. It also compares
// the enums the schema has with those the walk over a decoded value reaches:
// one in a map, or only in the type a decoder reads, would never be looked
// at.
func (r *Registry) Undescribed(types ...reflect.Type) []string {
	var out []string
	for _, t := range types {
		schema, walked := map[string]bool{}, map[string]bool{}
		out = append(out, r.schema(t).undescribed(t.String(), schema, map[*node]bool{})...)
		r.plan(t).paths(t.String(), walked, map[*enumPlan]bool{})
		for path := range schema {
			if !walked[path] {
				out = append(out, path+": an enum the walk does not reach")
			}
		}
		for path := range walked {
			if !schema[path] {
				out = append(out, path+": an enum the schema does not have")
			}
		}
	}
	slices.Sort(out)

	return out
}

// undescribed adds the paths of the enums under n to enums. above are the
// nodes n is in.
func (n *node) undescribed(path string, enums map[string]bool, above map[*node]bool) (out []string) {
	if n == nil || above[n] {
		return nil
	}
	above[n] = true
	defer delete(above, n)
	switch {
	case n.enum:
		enums[path] = true
	case n.kind != leafNode:
	case n.jt == 0:
		out = append(out, path+": the decoder of "+n.typ.String())
	case n.jt == String && !n.own && n.typ.Kind() == reflect.String && n.typ != reflect.TypeFor[string]():
		out = append(out, path+": the enum "+n.typ.String())
	}
	for _, f := range n.fields {
		out = append(out, f.node.undescribed(path+"."+f.name, enums, above)...)
	}
	elem := elemSeg
	if n.kind == mapNode {
		elem = "{}"
	}

	return append(out, n.elem.undescribed(path+elem, enums, above)...)
}

// paths adds the paths the walk looks at to enums.
func (p *enumPlan) paths(path string, enums map[string]bool, above map[*enumPlan]bool) {
	if p == nil || above[p] {
		return
	}
	above[p] = true
	defer delete(above, p)
	if p.enum != nil {
		enums[path] = true
	}
	for _, f := range p.fields {
		f.plan.paths(path+"."+f.name, enums, above)
	}
	p.elem.paths(path+elemSeg, enums, above)
}
