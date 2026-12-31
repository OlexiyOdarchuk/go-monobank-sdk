package undoc

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

// KeyMatch says how a decoder matches the keys of a body to the model's
// names.
type KeyMatch uint8

const (
	// FoldedKeys is how encoding/json does it: a field's name in any letter
	// case.
	FoldedKeys KeyMatch = iota
	// ExactKeys is for a reader of its own that takes a name only as the
	// model spells it.
	ExactKeys
)

// RepeatedKey finds the first key of body that its object already has, at any
// depth, and gives its path, such as "data.statementItem.amount"; "" when no
// object has a key twice. Two keys are the same when they are equal after
// unescaping, or are both the name of one field of t by match. The keys of a
// map and those t does not have are compared exactly.
//
// The path is made of the names of t and ends with "?" at the first key that
// is not one: such a key can be data. One longer than maxTitlePath is cut and
// ends with "...".
//
// isJSON is false, and body not looked through, when encoding/json does not
// read it: it is not JSON, or is nested deeper than 10 000 levels.
//
// It reads the tokens once and remembers each key once, so the cost grows
// with the length of body, whatever the number of keys in one object.
func (r *Registry) RepeatedKey(body []byte, t reflect.Type, match KeyMatch) (path string, isJSON bool) {
	if !json.Valid(body) {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	w := keyWalk{match: match, seen: map[seenKey]struct{}{}, next: keyPlace{node: r.schema(t)}}
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", true // the end: body is valid
		}
		if w.token(tok) {
			return w.path(), true
		}
	}
}

// RepeatedReason is the reason of a webhook for the path of [Registry.RepeatedKey],
// which says of a name of the SDK that it is repeated. Another name can be
// data, so it is not told where it is. The text is the one of monobank-rs.
func RepeatedReason(path, repeated string) string {
	if strings.HasSuffix(path, unknownSeg) {
		return "the body has a key twice"
	}

	return path + ": " + repeated
}

// keyPlace is a value in the body: its schema, nil where the model has none, and
// its segment in the path.
type keyPlace struct {
	node *node
	seg  string
}

// openValue is an object or a list that is not closed yet.
type openValue struct {
	keyPlace
	// object is the number of the object, from 1; 0 for a list.
	object int
	// inMember is true between a key and its value.
	inMember bool
}

// seenKey is a key of one object. One set for the whole body needs no other
// for each object.
type seenKey struct {
	object int
	name   string
}

type keyWalk struct {
	match   KeyMatch
	stack   []openValue
	seen    map[seenKey]struct{}
	objects int
	// next is the place of the value that comes next.
	next keyPlace
}

// token takes the next token, and reports whether it is a key that its object
// already has; next is then the key's place.
func (w *keyWalk) token(tok json.Token) (repeated bool) {
	delim, _ := tok.(json.Delim)
	if delim == '}' || delim == ']' {
		w.stack = w.stack[:len(w.stack)-1]

		return false
	}
	if n := len(w.stack); n > 0 {
		switch top := &w.stack[n-1]; {
		case top.object == 0:
			w.next = top.elem()
		case !top.inMember:
			top.inMember = true
			key, _ := tok.(string)
			var name string
			name, w.next = top.member(key, w.match)
			k := seenKey{top.object, name}
			_, repeated = w.seen[k]
			w.seen[k] = struct{}{}

			return repeated
		default:
			top.inMember = false
		}
	}
	switch delim {
	case '{':
		w.objects++
		w.stack = append(w.stack, openValue{keyPlace: w.next, object: w.objects})
	case '[':
		w.stack = append(w.stack, openValue{keyPlace: w.next})
	}

	return false
}

func (w *keyWalk) path() string {
	var p Path
	for i := 1; i <= len(w.stack); i++ {
		at := w.next
		if i < len(w.stack) {
			at = w.stack[i].keyPlace
		}
		longer := p.with(at.seg)
		if len(longer.String()) > maxTitlePath {
			return p.String() + "..."
		}
		p = longer
		if at.seg == unknownSeg {
			break
		}
	}

	return p.String()
}

// elem is the place of an element of a list.
func (p keyPlace) elem() keyPlace {
	if p.node == nil || p.node.kind != listNode {
		return keyPlace{seg: elemSeg}
	}

	return keyPlace{p.node.elem, elemSeg}
}

// member is the place of the value of key in an object. name tells the key
// from the object's others: the field's name when key is one.
func (p keyPlace) member(key string, match KeyMatch) (name string, value keyPlace) {
	if p.node == nil {
		return key, keyPlace{seg: unknownSeg}
	}
	if p.node.kind == mapNode {
		return key, keyPlace{p.node.elem, unknownSeg}
	}
	folded := key
	if match == FoldedKeys {
		folded = foldedToASCII.Replace(key)
	}
	i, ok := p.node.lookup(folded)
	if !ok || match == ExactKeys && p.node.fields[i].name != key {
		return key, keyPlace{seg: unknownSeg}
	}
	f := p.node.fields[i]

	return f.name, keyPlace{f.node, f.name}
}

// foldedToASCII replaces the two letters outside ASCII that encoding/json
// takes for ASCII ones; [node.lookup] does the letter case.
var foldedToASCII = strings.NewReplacer("\u017f", "s", "\u212a", "k")
